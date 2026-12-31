use std::env;
use std::fs;
use std::io::{self, BufRead, BufReader, Read, Write};
use std::net::{Ipv4Addr, SocketAddrV4, TcpStream};
use std::path::Path;
use std::process::{Child, Command, Stdio};
use std::time::Duration;

const TIMEOUT: Duration = Duration::from_secs(3);

struct Server(Child);

impl Drop for Server {
    fn drop(&mut self) {
        let _ = self.0.kill();
        let _ = self.0.wait();
    }
}

impl Server {
    fn start(binary: &str, aof: Option<&Path>) -> io::Result<(Self, SocketAddrV4)> {
        let mut command = Command::new(binary);
        if let Some(path) = aof {
            command.arg("-aof").arg(path);
        }
        let child = command.arg("-port=0").stdout(Stdio::piped()).spawn()?;
        let mut server = Server(child);
        let mut line = String::new();
        let output = server.0.stdout.take().expect("piped server stdout");
        BufReader::new(output.take(64)).read_line(&mut line)?;
        let address: SocketAddrV4 = line.trim().parse().expect("local server address");
        assert_eq!(*address.ip(), Ipv4Addr::LOCALHOST);
        Ok((server, address))
    }
}

struct Client(BufReader<TcpStream>);

impl Client {
    fn connect(address: SocketAddrV4) -> io::Result<Self> {
        let socket = TcpStream::connect_timeout(&address.into(), TIMEOUT)?;
        socket.set_read_timeout(Some(TIMEOUT))?;
        socket.set_write_timeout(Some(TIMEOUT))?;
        Ok(Self(BufReader::new(socket)))
    }

    fn check(&mut self, command: &str, expected: &str) -> io::Result<()> {
        writeln!(self.0.get_mut(), "{command}")?;
        self.expect(command, expected)
    }

    fn expect(&mut self, command: &str, expected: &str) -> io::Result<()> {
        let mut reply = String::new();
        self.0.by_ref().take(4098).read_line(&mut reply)?;
        assert_eq!(reply, format!("{expected}\n"), "command {command:?}");
        println!("{command} -> {expected}");
        Ok(())
    }
}

fn verify_recovery(binary: &str, path: &Path) -> io::Result<()> {
    const WRITERS: usize = 16;
    {
        let (server, address) = Server::start(binary, Some(path))?;
        let mut a = Client::connect(address)?;
        let mut b = Client::connect(address)?;
        a.check("SET color blue", "OK")?;
        b.check("SET color green", "OK")?;
        a.check("SET removed item", "OK")?;
        b.check("DEL removed", "1")?;
        a.check("SET renewed sample", "OK")?;
        b.check("EXPIRE renewed 1", "1")?;
        a.check("EXPIRE renewed 60", "1")?;
        b.check("SET short sample", "OK")?;
        b.check("EXPIRE short 1", "1")?;
        drop(server);
    }
    std::thread::sleep(Duration::from_millis(1100));
    {
        let (server, address) = Server::start(binary, Some(path))?;
        let mut client = Client::connect(address)?;
        client.check("GET color", "green")?;
        client.check("GET removed", "NOT_FOUND")?;
        client.check("GET renewed", "sample")?;
        client.check("TTL short", "-2")?;
        client.check("DEL color", "1")?;
        // Put writes in flight on separate sockets before awaiting any reply.
        let mut pending = Vec::new();
        for i in 0..WRITERS {
            let mut writer = Client::connect(address)?;
            let command = format!("SET batch-{i} value-{i}");
            writeln!(writer.0.get_mut(), "{command}")?;
            pending.push((writer, command));
        }
        for (mut writer, command) in pending {
            writer.expect(&command, "OK")?;
        }
        drop(server);
    }
    let (_server, address) = Server::start(binary, Some(path))?;
    let mut client = Client::connect(address)?;
    client.check("GET color", "NOT_FOUND")?;
    for i in 0..WRITERS {
        client.check(&format!("GET batch-{i}"), &format!("value-{i}"))?;
    }
    client.check("GET renewed", "sample")
}

fn main() -> io::Result<()> {
    let binary = env::args().nth(1).expect("usage: verify <keyport-binary>");
    {
        let (_server, address) = Server::start(&binary, None)?;
        let mut a = Client::connect(address)?;
        let mut b = Client::connect(address)?;
        a.check("PING", "PONG")?;
        a.check("SET color blue", "OK")?;
        b.check("GET color", "blue")?;
        b.check("DEL color", "1")?;
        a.check("GET color", "NOT_FOUND")?;
        a.check("DEL color", "0")?;
        b.check("SET incomplete", "ERR")?;
        b.check("PING", "PONG")?;
        a.check("SET temporary sample", "OK")?;
        b.check("TTL temporary", "-1")?;
        b.check("EXPIRE temporary 30", "1")?;
        a.check("EXPIRE temporary invalid", "ERR")?;
        a.check("GET temporary", "sample")?;
        a.check("EXPIRE temporary 1", "1")?;
        std::thread::sleep(Duration::from_millis(1100));
        b.check("GET temporary", "NOT_FOUND")?;
        b.check("TTL temporary", "-2")?;
        a.check("EXPIRE temporary 10", "0")?;
        a.check("DEL temporary", "0")?;

        a.0.get_mut().write_all(&[b'x'; 4097])?;
        assert!(a.0.fill_buf()?.is_empty(), "oversized line must close A");
        b.check("SET transient yes", "OK")?;
    }

    {
        let (_server, address) = Server::start(&binary, None)?;
        Client::connect(address)?.check("GET transient", "NOT_FOUND")?;
    }
    let dir = env::temp_dir().join(format!("keyport-check-{}", std::process::id()));
    fs::create_dir(&dir)?;
    let path = dir.join("data.aof");
    verify_recovery(&binary, &path)?;
    fs::remove_file(path)?;
    fs::remove_dir(dir)?;
    println!("PASS: shared state, expiration, connection isolation, memory restart and AOF recovery");
    Ok(())
}
