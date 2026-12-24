#![doc = include_str!("../README.md")]

use futures_util::StreamExt;
use rand::Rng;
use reqwest::{redirect::Policy, Client, StatusCode};
use serde_json::{Map, Value};
use std::{io, sync::Arc, time::Duration};
use tokio::{
    sync::{watch, RwLock},
    task::JoinHandle,
    time::{sleep, timeout},
};

const MAX_EVENT_BYTES: usize = 16 << 20;

pub struct BullshipClient {
    values: Arc<RwLock<Map<String, Value>>>,
    ready: watch::Receiver<Option<Result<(), String>>>,
    stop: watch::Sender<bool>,
    task: JoinHandle<()>,
}

impl BullshipClient {
    pub fn new(
        url: &str,
        key: &str,
        env: &str,
        context: Value,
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
        let client = Client::builder()
            .redirect(Policy::none())
            .connect_timeout(Duration::from_secs(10))
            .read_timeout(Duration::from_secs(50))
            .build()?;
        let url = format!(
            "{}/api/environments/{}/stream",
            base.as_str().trim_end_matches('/'),
            encode_path(env)
        );
        let context_json = serde_json::to_vec(&context)?;
        if context_json.len() > 8 << 10 {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                "context exceeds the 8 KiB limit",
            )
            .into());
        }
        let context = encode_base64(&context_json);
        let key = key.to_owned();
        let values = Arc::new(RwLock::new(Map::new()));
        let (ready_tx, ready) = watch::channel(None);
        let (stop, stop_rx) = watch::channel(false);
        let task = tokio::spawn(run(
            client,
            url,
            key,
            context,
            values.clone(),
            ready_tx,
            stop_rx,
        ));
        Ok(Self {
            values,
            ready,
            stop,
            task,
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
        self.values.read().await.get(key).cloned()
    }

    pub async fn close(self) {
        let _ = self.stop.send(true);
        let _ = self.task.await;
    }
}

async fn run(
    client: Client,
    url: String,
    key: String,
    context: String,
    values: Arc<RwLock<Map<String, Value>>>,
    ready: watch::Sender<Option<Result<(), String>>>,
    mut stop: watch::Receiver<bool>,
) {
    let mut attempt: u32 = 0;
    loop {
        if *stop.borrow() {
            return;
        }
        let result = tokio::select! {
            _ = stop.changed() => return,
            response = client
                .get(&url)
                .bearer_auth(&key)
                .header("Accept", "text/event-stream")
                .header("Bullship-Context", &context)
                .send() => response,
        };
        match result {
            Ok(response)
                if matches!(
                    response.status(),
                    StatusCode::UNAUTHORIZED | StatusCode::FORBIDDEN
                ) =>
            {
                let _ = ready.send(Some(Err(format!(
                    "bullship: stream returned {}",
                    response.status()
                ))));
                return;
            }
            Ok(response) if response.status().is_success() => {
                let mut stream = response.bytes_stream();
                let mut buffer = Vec::new();
                let mut event = String::new();
                let mut data = String::new();
                loop {
                    let mut invalid_event = false;
                    tokio::select! {
                        _ = stop.changed() => return,
                        next = stream.next() => match next {
                            Some(Ok(chunk)) => {
                                buffer.extend_from_slice(&chunk);
                                if buffer.len() > MAX_EVENT_BYTES {
                                    eprintln!("Bullship stream event exceeded the size limit");
                                    break;
                                }
                                while let Some(end) = find_delimiter(&buffer) {
                                    let block = buffer.drain(..end.0).collect::<Vec<_>>();
                                    buffer.drain(..end.1);
                                    if let Ok(text) = std::str::from_utf8(&block) {
                                        for line in text.lines() {
                                            if let Some(value) = line.strip_prefix("event:") {
                                                event = value.trim().to_owned();
                                            } else if let Some(value) = line.strip_prefix("data:") {
                                                if !data.is_empty() { data.push('\n'); }
                                                data.push_str(value.strip_prefix(' ').unwrap_or(value));
                                            }
                                        }
                                        if event == "flags" && !data.is_empty() {
                                            match serde_json::from_str::<Value>(&data) {
                                                Ok(Value::Object(snapshot)) => {
                                                    *values.write().await = snapshot;
                                                    let _ = ready.send(Some(Ok(())));
                                                    attempt = 0;
                                                }
                                                _ => {
                                                    eprintln!("Bullship stream sent an invalid flags event");
                                                    invalid_event = true;
                                                }
                                            }
                                        }
                                    }
                                    event.clear();
                                    data.clear();
                                    if invalid_event { break; }
                                }
                            }
                            Some(Err(error)) => {
                                eprintln!("Bullship stream read failed: {error}");
                                break;
                            }
                            None => break,
                        }
                    }
                    if invalid_event {
                        break;
                    }
                }
            }
            Ok(response) => eprintln!("Bullship stream reconnecting: HTTP {}", response.status()),
            Err(error) => eprintln!("Bullship stream reconnecting: {error}"),
        }
        let cap = 1000_u64
            .saturating_mul(1_u64 << attempt.min(16))
            .min(30_000);
        attempt = attempt.saturating_add(1);
        let jitter = rand::thread_rng().gen_range(0..cap.max(1));
        tokio::select! {
            _ = stop.changed() => return,
            _ = sleep(Duration::from_millis(jitter)) => {}
        }
    }
}

fn find_delimiter(buffer: &[u8]) -> Option<(usize, usize)> {
    for i in 0..buffer.len().saturating_sub(1) {
        if buffer[i..].starts_with(b"\n\n") {
            return Some((i, 2));
        }
        if buffer[i..].starts_with(b"\r\n\r\n") {
            return Some((i, 4));
        }
    }
    None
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
