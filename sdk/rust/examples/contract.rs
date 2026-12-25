use bullship_sdk::{BullshipClient, Options};
use serde_json::{json, Value};
use std::{io, sync::Arc, time::Duration};

fn millis(command: &Value, field: &str) -> Duration {
    Duration::from_millis(command[field].as_u64().unwrap_or_default())
}

async fn execute(
    client: &mut Option<Arc<BullshipClient>>,
    command: &Value,
) -> Result<Value, Box<dyn std::error::Error + Send + Sync>> {
    let text = |field: &str| command[field].as_str().unwrap_or_default();
    if text("op") == "new" {
        let options = Options::default()
            .reconnect_max(millis(command, "reconnectMs"))
            .idle_timeout(millis(command, "idleMs"))
            .experiments(command["experiments"].as_bool().unwrap_or_default());
        let context = command["context"].clone();
        *client = Some(Arc::new(BullshipClient::with_options(
            text("url"),
            text("key"),
            text("env"),
            context,
            options,
        )?));
        return Ok(Value::Null);
    }
    if text("op") == "close" {
        if let Some(client) = client.take().and_then(Arc::into_inner) {
            client.close().await;
        }
        return Ok(Value::Null);
    }
    let Some(client) = client else {
        return match text("op") {
            "enabled" => Ok(json!(false)),
            "value" => Ok(command["fallback"].clone()),
            "track" => Ok(Value::Null),
            _ => Err("the client is closed".into()),
        };
    };
    match text("op") {
        "ready" => {
            let client = Arc::get_mut(client).ok_or("the client is in use")?;
            client.ready(millis(command, "timeoutMs")).await?
        }
        "readMany" => {
            let count = command["count"].as_u64().unwrap_or_default();
            let readers: Vec<_> = (0..8)
                .map(|_| {
                    let client = client.clone();
                    let flag = text("flag").to_owned();
                    tokio::spawn(async move {
                        for _ in 0..count / 8 {
                            client.get_value(&flag).await;
                        }
                    })
                })
                .collect();
            for reader in readers {
                reader.await?;
            }
        }
        "track" => {
            let value = match command["value"].as_str() {
                Some(special) => special.parse()?,
                None => command["value"].as_f64().unwrap_or(1.0),
            };
            for _ in 0..command["count"].as_u64().unwrap_or_default() {
                client.track(text("metric"), value).await;
            }
        }
        "enabled" => return Ok(json!(client.is_enabled(text("flag")).await)),
        "value" => {
            let value = client.get_value(text("flag")).await;
            return Ok(value.unwrap_or_else(|| command["fallback"].clone()));
        }
        op => return Err(format!("unknown command {op}").into()),
    }
    Ok(Value::Null)
}

#[tokio::main]
async fn main() {
    let mut client = None;
    loop {
        let line = tokio::task::spawn_blocking(|| {
            let mut line = String::new();
            io::stdin().read_line(&mut line).map(|_| line)
        });
        let line = line.await.unwrap().unwrap();
        if line.is_empty() {
            return;
        }
        let command = serde_json::from_str(&line).unwrap();
        let answer = match execute(&mut client, &command).await {
            Ok(value) => json!({ "value": value }),
            Err(error) => json!({ "error": error.to_string() }),
        };
        println!("{answer}");
    }
}
