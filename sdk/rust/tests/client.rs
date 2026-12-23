use bullship_sdk::BullshipClient;
use serde_json::json;
use std::{
    io::{Read, Write},
    net::TcpListener,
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
