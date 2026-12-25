use reqwest::{header::CONTENT_TYPE, redirect::Policy, Client};
use serde_json::{json, Value};
use std::{
    collections::{HashMap, HashSet, VecDeque},
    sync::{Arc, Mutex, MutexGuard, PoisonError},
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::{
    sync::Notify,
    task::JoinHandle,
    time::{interval_at, timeout_at, Instant, MissedTickBehavior},
};

const INTERVAL: Duration = Duration::from_secs(10);
const REQUEST_LIMIT: Duration = Duration::from_secs(10);
const CLOSE_LIMIT: Duration = Duration::from_secs(5);
const MAX_BATCH_AGE: Duration = Duration::from_secs(30 * 60);
const DROP_REPORT_EVERY: Duration = Duration::from_secs(60);
const BATCH: usize = 500;
const MAX_QUEUED: usize = 10_000;
const MAX_SEEN: usize = 10_000;
const MAX_UNIT_BYTES: usize = 128;
const MAX_VALUE: f64 = 1e12;

pub(crate) type Assignments = HashMap<String, Assignment>;

pub(crate) struct Assignment {
    experiment: String,
    unit: String,
    variant: u64,
    metrics: Vec<String>,
}

impl Assignment {
    fn parse(value: &Value) -> Option<Self> {
        Some(Self {
            experiment: value["experiment"].as_str()?.to_owned(),
            unit: value["unit"].as_str()?.to_owned(),
            variant: value["variant"].as_u64()?,
            metrics: value["metrics"]
                .as_array()?
                .iter()
                .map(|metric| metric.as_str().map(str::to_owned))
                .collect::<Option<_>>()?,
        })
    }
}

pub(crate) fn parse_assignments(data: &str) -> Result<Assignments, String> {
    let value: Value = serde_json::from_str(data).map_err(|error| error.to_string())?;
    value
        .as_object()
        .and_then(|flags| {
            flags
                .iter()
                .map(|(flag, value)| Some((flag.clone(), Assignment::parse(value)?)))
                .collect()
        })
        .ok_or_else(|| "an experiments event has the wrong shape".to_owned())
}

pub(crate) struct Reporter {
    pub(crate) shared: Arc<Shared>,
    task: JoinHandle<()>,
}

impl Reporter {
    pub(crate) fn new(
        base: &str,
        key: &str,
        user_agent: &str,
        instance: &str,
    ) -> Result<Self, reqwest::Error> {
        let client = Client::builder()
            .redirect(Policy::none())
            .user_agent(user_agent)
            .build()?;
        let shared = Arc::new(Shared::default());
        let sender = Sender {
            client,
            url: format!("{base}/api/experiment-events"),
            key: key.to_owned(),
            instance: instance.to_owned(),
            shared: shared.clone(),
        };
        Ok(Self {
            shared,
            task: tokio::spawn(sender.run()),
        })
    }

    pub(crate) fn stop(&self) {
        self.shared
            .state()
            .deadline
            .get_or_insert_with(|| Instant::now() + CLOSE_LIMIT);
        self.shared.wake.notify_one();
    }

    pub(crate) async fn join(mut self) {
        let deadline = self.shared.state().deadline;
        if let Some(deadline) = deadline {
            let _ = timeout_at(deadline, &mut self.task).await;
        }
    }
}

impl Drop for Reporter {
    fn drop(&mut self) {
        self.task.abort();
    }
}

#[derive(Default)]
pub(crate) struct Shared {
    state: Mutex<State>,
    wake: Notify,
}

#[derive(Default)]
struct State {
    assignments: Assignments,
    seen: HashSet<(String, String)>,
    seen_order: VecDeque<(String, String)>,
    exposures: VecDeque<Value>,
    values: VecDeque<Value>,
    dropped: u64,
    deadline: Option<Instant>,
}

impl State {
    fn queued(&self) -> usize {
        self.exposures.len() + self.values.len()
    }

    fn fits(&mut self, unit: &str) -> bool {
        if unit.len() > MAX_UNIT_BYTES {
            return false;
        }
        if self.queued() < MAX_QUEUED {
            return true;
        }
        self.dropped += 1;
        false
    }
}

impl Shared {
    fn state(&self) -> MutexGuard<'_, State> {
        self.state.lock().unwrap_or_else(PoisonError::into_inner)
    }

    pub(crate) fn assign(&self, next: Assignments) {
        let mut state = self.state();
        let kept: HashSet<&str> = next.values().map(|a| a.experiment.as_str()).collect();
        if state
            .assignments
            .values()
            .any(|a| !kept.contains(a.experiment.as_str()))
        {
            state.seen.clear();
            state.seen_order.clear();
        }
        state.assignments = next;
    }

    pub(crate) fn expose(&self, flag: &str) {
        let mut state = self.state();
        if state.deadline.is_some() {
            return;
        }
        let Some(assignment) = state.assignments.get(flag) else {
            return;
        };
        let pair = (assignment.experiment.clone(), assignment.unit.clone());
        let variant = assignment.variant;
        if state.seen.contains(&pair) || !state.fits(&pair.1) {
            return;
        }
        if state.seen.len() >= MAX_SEEN {
            if let Some(oldest) = state.seen_order.pop_front() {
                state.seen.remove(&oldest);
            }
        }
        let exposure =
            json!({"experiment": pair.0, "unit": pair.1, "variant": variant, "at": now_ms()});
        state.seen.insert(pair.clone());
        state.seen_order.push_back(pair);
        state.exposures.push_back(exposure);
        self.wake_when_full(&state);
    }

    pub(crate) fn track(&self, metric: &str, value: f64) {
        if value.is_nan() || value.abs() > MAX_VALUE {
            return;
        }
        let mut state = self.state();
        if state.deadline.is_some() {
            return;
        }
        let listed: Vec<(String, String)> = state
            .assignments
            .values()
            .filter(|a| a.metrics.iter().any(|listed| listed == metric))
            .map(|a| (a.experiment.clone(), a.unit.clone()))
            .collect();
        for (experiment, unit) in listed {
            if state.fits(&unit) {
                state.values.push_back(json!({"experiment": experiment, "metric": metric, "unit": unit, "value": value, "at": now_ms()}));
            }
        }
        self.wake_when_full(&state);
    }

    fn wake_when_full(&self, state: &State) {
        if state.queued() >= BATCH {
            self.wake.notify_one();
        }
    }

    fn take_batch(&self) -> Option<Batch> {
        let mut state = self.state();
        if state.queued() == 0 {
            return None;
        }
        let count = state.exposures.len().min(BATCH);
        let exposures: Vec<Value> = state.exposures.drain(..count).collect();
        let count = state.values.len().min(BATCH - count);
        let values: Vec<Value> = state.values.drain(..count).collect();
        drop(state);
        let id = format!("{:032x}", rand::random::<u128>());
        Some(Batch {
            created: Instant::now(),
            body: json!({"id": id, "exposures": exposures, "values": values}).to_string(),
        })
    }
}

struct Batch {
    created: Instant,
    body: String,
}

struct Sender {
    client: Client,
    url: String,
    key: String,
    instance: String,
    shared: Arc<Shared>,
}

impl Sender {
    async fn run(self) {
        let mut tick = interval_at(Instant::now() + INTERVAL, INTERVAL);
        tick.set_missed_tick_behavior(MissedTickBehavior::Delay);
        let mut unsent = None;
        let mut drop_reported: Option<Instant> = None;
        loop {
            let ticked = tokio::select! {
                _ = tick.tick() => true,
                _ = self.shared.wake.notified() => false,
            };
            let (closing, queued) = {
                let state = self.shared.state();
                (state.deadline.is_some(), state.queued())
            };
            if !ticked && !closing && (unsent.is_some() || queued < BATCH) {
                continue;
            }
            if drop_reported.is_none_or(|at| at.elapsed() >= DROP_REPORT_EVERY) {
                let dropped = std::mem::take(&mut self.shared.state().dropped);
                if dropped > 0 {
                    drop_reported = Some(Instant::now());
                    eprintln!(
                        "Bullship dropped {dropped} experiment events, because the queue is full"
                    );
                }
            }
            self.flush(&mut unsent).await;
            if closing {
                return;
            }
        }
    }

    async fn flush(&self, unsent: &mut Option<Batch>) {
        loop {
            if unsent.is_none() {
                *unsent = self.shared.take_batch();
            }
            let Some(batch) = unsent.as_ref() else {
                return;
            };
            let deadline = self.shared.state().deadline;
            let limit = deadline.map_or(REQUEST_LIMIT, |deadline| {
                REQUEST_LIMIT.min(deadline.saturating_duration_since(Instant::now()))
            });
            if limit.is_zero() {
                return;
            }
            let result = self
                .client
                .post(&self.url)
                .bearer_auth(&self.key)
                .header(CONTENT_TYPE, "application/json")
                .header("X-Bullship-Instance", &self.instance)
                .timeout(limit)
                .body(batch.body.clone())
                .send()
                .await;
            let (error, refused) = match result {
                Ok(response) if response.status().is_success() => {
                    *unsent = None;
                    continue;
                }
                Ok(response) => {
                    let status = response.status();
                    let refused = status.is_client_error() && !matches!(status.as_u16(), 408 | 429);
                    (format!("HTTP {status}"), refused)
                }
                Err(error) => (error.to_string(), false),
            };
            if refused || batch.created.elapsed() > MAX_BATCH_AGE {
                *unsent = None;
            }
            eprintln!("Bullship experiment events failed: {error}");
            return;
        }
    }
}

fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_or(0, |since| since.as_millis() as u64)
}
