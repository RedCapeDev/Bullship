use bullship_sdk::{BullshipClient, Options};
use serde_json::{json, Value};
use std::{io, time::Duration};

fn millis(command: &Value, field: &str) -> Duration {
    Duration::from_millis(command[field].as_u64().unwrap_or_default())
}

async fn execute(
    client: &mut Option<BullshipClient>,
    command: &Value,
) -> Result<Value, Box<dyn std::error::Error + Send + Sync>> {
    let text = |field: &str| command[field].as_str().unwrap_or_default();
    if text("op") == "new" {
        let options = Options::default()
            .reconnect_max(millis(command, "reconnectMs"))
            .idle_timeout(millis(command, "idleMs"));
        let context = command["context"].clone();
        *client = Some(BullshipClient::with_options(
            text("url"),
            text("key"),
            text("env"),
            context,
            options,
        )?);
        return Ok(Value::Null);
    }
    if text("op") == "close" {
        if let Some(client) = client.take() {
            client.close().await;
        }
        return Ok(Value::Null);
    }
    let client = client.as_mut().ok_or("the client is closed")?;
    match text("op") {
        "ready" => client.ready(millis(command, "timeoutMs")).await?,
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
