use bullship_sdk::BullshipClient;
use serde_json::json;
use std::{
    io::{Read, Write},
    net::{TcpListener, TcpStream},
    thread,
    time::Duration,
};

#[tokio::test]
async fn reads_remote_snapshot_and_context() {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let address = listener.local_addr().unwrap();
    let server = thread::spawn(move || {
        let (mut socket, _) = listener.accept().unwrap();
        let mut request = Vec::new();
        loop {
            let mut byte = [0];
            socket.read_exact(&mut byte).unwrap();
            request.push(byte[0]);
            if request.ends_with(b"\r\n\r\n") {
                break;
            }
        }
        let request = String::from_utf8_lossy(&request).to_ascii_lowercase();
        assert!(request.contains("authorization: bearer test-key"));
        assert!(request.contains("bullship-context: eyj1c2vyswqioii0mij9"));
        socket.write_all(b"HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\nevent: flags\ndata: {\"checkout\":true,\"count\":3}\n\n").unwrap();
        socket.flush().unwrap();
    });
    let mut client = BullshipClient::new(
        &format!("http://{address}"),
        "test-key",
        "prod",
        json!({"userId": "42"}),
    )
    .unwrap();
    client.ready(Duration::from_secs(2)).await.unwrap();
    assert!(client.is_enabled("checkout").await);
    assert_eq!(client.get_value("count").await, Some(json!(3)));
    client.close().await;
    server.join().unwrap();
}

const STREAM_HEAD: &str = "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n";

fn accept_stream(listener: &TcpListener) -> TcpStream {
    let (mut socket, _) = listener.accept().unwrap();
    let mut request = Vec::new();
    let mut byte = [0];
    while !request.ends_with(b"\r\n\r\n") {
        socket.read_exact(&mut byte).unwrap();
        request.push(byte[0]);
    }
    socket.write_all(STREAM_HEAD.as_bytes()).unwrap();
    socket
}

fn send_count(socket: &mut TcpStream, count: u32) {
    write!(socket, "event: flags\ndata: {{\"count\":{count}}}\n\n").unwrap();
}

async fn wait_for_count(client: &BullshipClient, count: u32) {
    tokio::time::timeout(Duration::from_secs(5), async {
        while client.get_value("count").await != Some(json!(count)) {
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
    })
    .await
    .unwrap();
}

async fn skip(duration: Duration) {
    tokio::time::pause();
    tokio::time::advance(duration).await;
    tokio::time::resume();
}

async fn connect(listener: TcpListener) -> (BullshipClient, TcpListener, TcpStream) {
    let url = format!("http://{}", listener.local_addr().unwrap());
    let client = BullshipClient::new(&url, "test-key", "prod", json!({})).unwrap();
    let (listener, socket) = tokio::task::spawn_blocking(move || {
        let socket = accept_stream(&listener);
        (listener, socket)
    })
    .await
    .unwrap();
    (client, listener, socket)
}

#[tokio::test]
async fn keeps_an_active_stream_open() {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let (client, _listener, mut socket) = connect(listener).await;
    for count in 1..=4 {
        send_count(&mut socket, count);
        wait_for_count(&client, count).await;
        skip(Duration::from_secs(40)).await;
    }
    client.close().await;
}

#[tokio::test]
async fn replaces_a_silent_stream() {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let (client, listener, mut socket) = connect(listener).await;
    send_count(&mut socket, 1);
    wait_for_count(&client, 1).await;
    skip(Duration::from_secs(51)).await;
    let mut replacement = tokio::task::spawn_blocking(move || accept_stream(&listener))
        .await
        .unwrap();
    send_count(&mut replacement, 2);
    wait_for_count(&client, 2).await;
    client.close().await;
}
