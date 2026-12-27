//go:build ignore

// Local load generator for probe.py. No dialing or listening: inherit already
// connected loopback pairs and drain each direction to EOF before reporting.
package main

import (
	"encoding/json"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"time"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func endpoint(arg string) *net.TCPConn {
	fd, err := strconv.Atoi(arg)
	check(err)
	file := os.NewFile(uintptr(fd), "endpoint")
	conn, err := net.FileConn(file)
	check(err)
	check(file.Close())
	tcp := conn.(*net.TCPConn)
	for _, addr := range []net.Addr{tcp.LocalAddr(), tcp.RemoteAddr()} {
		if !addr.(*net.TCPAddr).IP.IsLoopback() {
			log.Fatal("not loopback")
		}
	}
	return tcp
}

func stream(src, dst *net.TCPConn, end time.Time, done chan<- int64) {
	sent := make(chan int64, 1)
	go func() {
		var total int64
		buf := make([]byte, 256*1024)
		for time.Now().Before(end) {
			n, err := src.Write(buf)
			check(err)
			total += int64(n)
		}
		check(src.CloseWrite())
		sent <- total
	}()
	buf := make([]byte, 256*1024)
	var received int64
	for {
		n, err := dst.Read(buf)
		received += int64(n)
		if err == io.EOF {
			break
		}
		check(err)
	}
	if received != <-sent || received == 0 {
		log.Fatal("incomplete stream")
	}
	done <- received
}

func main() {
	if len(os.Args) < 4 || len(os.Args)%2 != 0 {
		log.Fatal("expected duration and pairs of socket descriptors")
	}
	duration, err := time.ParseDuration(os.Args[1])
	check(err)
	var sockets []*net.TCPConn
	for _, arg := range os.Args[2:] {
		sockets = append(sockets, endpoint(arg))
	}
	up, down := make(chan int64), make(chan int64)
	start := time.Now()
	end := start.Add(duration)
	for i := 0; i < len(sockets); i += 2 {
		client, target := sockets[i], sockets[i+1]
		check(client.SetDeadline(end.Add(10 * time.Second)))
		check(target.SetDeadline(end.Add(10 * time.Second)))
		go stream(client, target, end, up)
		go stream(target, client, end, down)
	}
	var upload, download int64
	for i := 0; i < len(sockets); i += 2 {
		upload += <-up
		download += <-down
	}
	check(json.NewEncoder(os.Stdout).Encode(map[string]any{
		"upload": upload, "download": download, "seconds": time.Since(start).Seconds(),
	}))
}
