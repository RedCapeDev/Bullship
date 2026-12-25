#![doc = include_str!("../README.md")]

mod experiments;

use experiments::{parse_assignments, Assignments, Reporter, Shared};
use futures_util::StreamExt;
use reqwest::{redirect::Policy, Client, Request, Response, StatusCode};
use serde_json::{Map, Value};
use std::{io, sync::Arc, time::Duration};
use tokio::{
    sync::{watch, RwLock},
    task::JoinHandle,
    time::{sleep, timeout},
};

const MAX_EVENT_BYTES: usize = 16 << 20;

#[derive(Clone, Debug)]
pub struct Options {
    reconnect_max: Duration,
    idle_timeout: Duration,
    experiments: bool,
}

impl Default for Options {
    fn default() -> Self {
        Self {
            reconnect_max: Duration::from_secs(30),
            idle_timeout: Duration::from_secs(50),
            experiments: false,
        }
    }
}

impl Options {
    pub fn reconnect_max(mut self, wait: Duration) -> Self {
        self.reconnect_max = wait.max(Duration::from_millis(10));
        self
    }

    pub fn idle_timeout(mut self, limit: Duration) -> Self {
        self.idle_timeout = limit.max(Duration::from_millis(100));
        self
    }

    pub fn experiments(mut self, enabled: bool) -> Self {
        self.experiments = enabled;
        self
    }
}

pub struct BullshipClient {
    values: Arc<RwLock<Map<String, Value>>>,
    ready: watch::Receiver<Option<Result<(), String>>>,
    stop: watch::Sender<bool>,
    task: JoinHandle<()>,
    reporter: Option<Reporter>,
}

impl BullshipClient {
    pub fn new(
        url: &str,
        key: &str,
        env: &str,
        context: Value,
    ) -> Result<Self, Box<dyn std::error::Error + Send + Sync>> {
        Self::with_options(url, key, env, context, Options::default())
    }

    pub fn with_options(
        url: &str,
        key: &str,
        env: &str,
        context: Value,
        options: Options,
    ) -> Result<Self, Box<dyn std::error::Error + Send + Sync>> {
        if url.is_empty() || key.is_empty() || env.is_empty() {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                "url, key, and env are required",
            )
            .into());
        }
        let base = reqwest::Url::parse(url)?;
        if !matches!(base.scheme(), "http" | "https") || base.host_str().is_none() {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                "url must be an absolute http(s) URL",
            )
            .into());
        }
        if base.query().is_some() || base.fragment().is_some() || !context.is_object() {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                "base URL must not include a query or fragment and context must be a JSON object",
            )
            .into());
        }
        let user_agent = concat!("bullship-rust/", env!("CARGO_PKG_VERSION"));
        let instance = format!("{:016x}", rand::random::<u64>());
        let client = Client::builder()
            .redirect(Policy::none())
            .connect_timeout(Duration::from_secs(10))
            .read_timeout(options.idle_timeout)
            .user_agent(user_agent)
            .build()?;
        let base = base.as_str().trim_end_matches('/');
        let url = format!("{base}/api/environments/{}/stream", encode_path(env));
        let context_json = serde_json::to_vec(&context)?;
        if context_json.len() > 8 << 10 {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                "context exceeds the 8 KiB limit",
            )
            .into());
        }
        let mut request = client
            .get(url)
            .bearer_auth(key)
            .header("Accept", "text/event-stream")
            .header("Bullship-Context", encode_base64(&context_json))
            .header("X-Bullship-Instance", &instance);
        if options.experiments {
            request = request.header("Bullship-Experiments", "1");
        }
        let request = request.build()?;
        let reporter = options
            .experiments
            .then(|| Reporter::new(base, key, user_agent, &instance))
            .transpose()?;
        let values = Arc::new(RwLock::new(Map::new()));
        let (ready_tx, ready) = watch::channel(None);
        let (stop, stop_rx) = watch::channel(false);
        let stream = Stream {
            client,
            request,
            reconnect_max: options.reconnect_max,
            values: values.clone(),
            ready: ready_tx,
            experiments: reporter.as_ref().map(|reporter| reporter.shared.clone()),
        };
        let task = tokio::spawn(run(stream, stop_rx));
        Ok(Self {
            values,
            ready,
            stop,
            task,
            reporter,
        })
    }

    pub async fn ready(&mut self, wait: Duration) -> Result<(), String> {
        if let Some(result) = self.ready.borrow().clone() {
            return result;
        }
        timeout(wait, async {
            loop {
                self.ready
                    .changed()
                    .await
                    .map_err(|_| "bullship: client stopped before ready".to_string())?;
                if let Some(result) = self.ready.borrow().clone() {
                    return result;
                }
            }
        })
        .await
        .map_err(|_| "bullship: not ready before timeout".to_string())?
    }

    pub async fn is_enabled(&self, key: &str) -> bool {
        self.get_value(key).await == Some(Value::Bool(true))
    }

    pub async fn get_value(&self, key: &str) -> Option<Value> {
        let values = self.values.read().await;
        if let Some(reporter) = &self.reporter {
            reporter.shared.expose(key);
        }
        values.get(key).cloned()
    }

    pub async fn track(&self, metric: &str, value: f64) {
        if let Some(reporter) = &self.reporter {
            reporter.shared.track(metric, value);
        }
    }

    pub async fn close(self) {
        if let Some(reporter) = &self.reporter {
            reporter.stop();
        }
        let _ = self.stop.send(true);
        let _ = self.task.await;
        if let Some(reporter) = self.reporter {
            reporter.join().await;
        }
    }
}

struct Stream {
    client: Client,
    request: Request,
    reconnect_max: Duration,
    values: Arc<RwLock<Map<String, Value>>>,
    ready: watch::Sender<Option<Result<(), String>>>,
    experiments: Option<Arc<Shared>>,
}

enum Failure {
    Denied(String),
    Retry(String, Duration),
}

impl From<String> for Failure {
    fn from(message: String) -> Self {
        Failure::Retry(message, Duration::ZERO)
    }
}

async fn run(stream: Stream, mut stop: watch::Receiver<bool>) {
    tokio::select! {
        _ = stop.changed() => {}
        _ = stream.keep_open() => {}
    }
}

impl Stream {
    async fn keep_open(&self) {
        let mut attempt: u32 = 0;
        loop {
            let mut retry_after = Duration::ZERO;
            match self.consume(&mut attempt).await {
                Ok(()) => {}
                Err(Failure::Denied(message)) => {
                    let _ = self.ready.send(Some(Err(message)));
                    return;
                }
                Err(Failure::Retry(message, wait)) => {
                    eprintln!("Bullship stream reconnecting: {message}");
                    retry_after = wait;
                }
            }
            let cap = self
                .reconnect_max
                .min(Duration::from_millis(1000 << attempt.min(16)));
            attempt = attempt.saturating_add(1);
            sleep(retry_after + cap.mul_f64(rand::random())).await;
        }
    }

    async fn consume(&self, attempt: &mut u32) -> Result<(), Failure> {
        let request = self.request.try_clone().expect("a GET request has no body");
        let response = self
            .client
            .execute(request)
            .await
            .map_err(|error| error.to_string())?;
        let status = response.status();
        if matches!(status, StatusCode::UNAUTHORIZED | StatusCode::FORBIDDEN) {
            return Err(Failure::Denied(format!(
                "bullship: stream returned {status}"
            )));
        }
        if !status.is_success() {
            return Err(Failure::Retry(
                format!("HTTP {status}"),
                self.retry_after(&response),
            ));
        }
        let mut body = response.bytes_stream();
        let mut events = Events {
            experiments: self.experiments.is_some(),
            ..Events::default()
        };
        while let Some(chunk) = body.next().await {
            let mut snapshots = Vec::new();
            let result = events.feed(&chunk.map_err(|error| error.to_string())?, &mut snapshots);
            for (snapshot, assignments) in snapshots {
                let mut values = self.values.write().await;
                *values = snapshot;
                if let Some(experiments) = &self.experiments {
                    experiments.assign(assignments);
                }
                drop(values);
                *attempt = 0;
                let _ = self.ready.send(Some(Ok(())));
            }
            result?;
        }
        Ok(())
    }

    fn retry_after(&self, response: &Response) -> Duration {
        response
            .headers()
            .get("Retry-After")
            .and_then(|value| value.to_str().ok())
            .and_then(|value| value.trim().parse::<u32>().ok())
            .map_or(Duration::ZERO, |seconds| {
                Duration::from_secs(seconds.into()).min(self.reconnect_max)
            })
    }
}

type Snapshot = (Map<String, Value>, Assignments);

#[derive(Default)]
struct Events {
    buffer: Vec<u8>,
    event: String,
    data: String,
    size: usize,
    experiments: bool,
    staged: Assignments,
}

impl Events {
    fn feed(&mut self, chunk: &[u8], snapshots: &mut Vec<Snapshot>) -> Result<(), String> {
        let mut rest = chunk;
        while let Some(end) = rest.iter().position(|byte| *byte == b'\n') {
            self.buffer.extend_from_slice(&rest[..end]);
            self.size += end + 1;
            self.check_size()?;
            rest = &rest[end + 1..];
            let line = std::mem::take(&mut self.buffer);
            let line = std::str::from_utf8(&line).map_err(|error| error.to_string())?;
            self.line(line.strip_suffix('\r').unwrap_or(line), snapshots)?;
        }
        self.buffer.extend_from_slice(rest);
        self.size += rest.len();
        self.check_size()
    }

    fn line(&mut self, line: &str, snapshots: &mut Vec<Snapshot>) -> Result<(), String> {
        if line.is_empty() {
            let event = std::mem::take(&mut self.event);
            let data = std::mem::take(&mut self.data);
            self.size = 0;
            if event == "flags" && !data.is_empty() {
                let values = serde_json::from_str(&data).map_err(|error| error.to_string())?;
                snapshots.push((values, std::mem::take(&mut self.staged)));
            } else if event == "experiments" && self.experiments && !data.is_empty() {
                self.staged = parse_assignments(&data)?;
            }
        } else if let Some(value) = line.strip_prefix("event:") {
            self.event = value.trim().to_owned();
        } else if let Some(value) = line.strip_prefix("data:") {
            if !self.data.is_empty() {
                self.data.push('\n');
            }
            self.data.push_str(value.strip_prefix(' ').unwrap_or(value));
        }
        Ok(())
    }

    fn check_size(&self) -> Result<(), String> {
        if self.size > MAX_EVENT_BYTES {
            return Err("an event exceeds the size limit".to_owned());
        }
        Ok(())
    }
}

fn encode_path(value: &str) -> String {
    value
        .bytes()
        .map(|b| match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                (b as char).to_string()
            }
            _ => format!("%{b:02X}"),
        })
        .collect()
}

fn encode_base64(data: &[u8]) -> String {
    const TABLE: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let mut out = String::new();
    for chunk in data.chunks(3) {
        let a = chunk[0] as u32;
        let b = *chunk.get(1).unwrap_or(&0) as u32;
        let c = *chunk.get(2).unwrap_or(&0) as u32;
        out.push(TABLE[(a >> 2) as usize] as char);
        out.push(TABLE[(((a & 3) << 4) | (b >> 4)) as usize] as char);
        out.push(if chunk.len() > 1 {
            TABLE[(((b & 15) << 2) | (c >> 6)) as usize] as char
        } else {
            '='
        });
        out.push(if chunk.len() > 2 {
            TABLE[(c & 63) as usize] as char
        } else {
            '='
        });
    }
    out
}
