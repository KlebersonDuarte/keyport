use std::env;
use std::io::{self, BufRead, BufReader, Read, Write};
use std::net::{Ipv4Addr, SocketAddrV4, TcpStream};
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
    fn start(binary: &str) -> io::Result<(Self, SocketAddrV4)> {
        let child = Command::new(binary)
            .arg("-port=0")
            .stdout(Stdio::piped())
            .spawn()?;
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
        let mut reply = String::new();
        self.0.by_ref().take(4098).read_line(&mut reply)?;
        assert_eq!(reply, format!("{expected}\n"), "command {command:?}");
        println!("{command} -> {expected}");
        Ok(())
    }
}

fn main() -> io::Result<()> {
    let binary = env::args().nth(1).expect("usage: verify <keyport-binary>");
    {
        let (_server, address) = Server::start(&binary)?;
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

    let (_server, address) = Server::start(&binary)?;
    Client::connect(address)?.check("GET transient", "NOT_FOUND")?;
    println!("PASS: shared state, expiration, recovery, connection isolation and restart");
    Ok(())
}
