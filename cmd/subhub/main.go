// Command subhub aggregates proxy subscriptions behind fixed links.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"subhub/internal/core"
	"subhub/internal/httpapi"
	"subhub/internal/service"
	"subhub/internal/stats"
	"subhub/internal/store"
	"subhub/web"
)

const usage = `用法：
  subhub serve        [-data 目录] [-listen 地址] [-trusted-proxies 网段,网段]
  subhub set-password [-data 目录] [-user 用户名]
  subhub backup       [-data 目录] 文件

每个参数也可以用环境变量设置：SUBHUB_DATA、SUBHUB_LISTEN、SUBHUB_TRUSTED_PROXIES。
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(strings.TrimSpace(usage))
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	data := fs.String("data", env("SUBHUB_DATA", "data"), "")
	switch args[0] {
	case "validate": // internal: child process of core.Validate
		if len(args) != 2 {
			return errors.New("usage: validate <dir>")
		}
		return core.ValidateMain(os.Stdin, args[1])
	case "serve":
		listen := fs.String("listen", env("SUBHUB_LISTEN", "127.0.0.1:8080"), "")
		trusted := fs.String("trusted-proxies", env("SUBHUB_TRUSTED_PROXIES", ""), "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return serve(*data, *listen, *trusted)
	case "set-password":
		user := fs.String("user", "admin", "")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return setPassword(*data, *user)
	case "backup":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New(strings.TrimSpace(usage))
		}
		if _, err := os.Stat(filepath.Join(*data, store.FileName)); err != nil {
			return fmt.Errorf("在 %s 里没有找到数据库，请检查 -data", *data)
		}
		st, err := store.Open(*data)
		if err != nil {
			return err
		}
		return errors.Join(st.Backup(fs.Arg(0)), st.Close())
	}
	return errors.New(strings.TrimSpace(usage))
}

func parsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if ip, err := netip.ParseAddr(part); err == nil {
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("可信代理网段 %q 无效", part)
		}
		out = append(out, p)
	}
	return out, nil
}

func serve(data, listen, trusted string) error {
	proxies, err := parsePrefixes(trusted)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serveHTTP(ctx, data, ln, proxies)
}

func serveHTTP(parent context.Context, data string, ln net.Listener, proxies []netip.Prefix) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	st, err := store.Open(data)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	svc := service.New(service.Options{Store: st, Dir: data, Exe: exe})
	opt := httpapi.Options{Service: svc, Store: st, Web: web.Files(), TrustedProxies: proxies}
	var background sync.WaitGroup
	ctx, stop := context.WithCancel(parent)
	if db, err := stats.Open(data); err != nil {
		slog.Warn("流量统计库不可用，已停用采集")
	} else {
		defer func() { _ = db.Close() }()
		manager := stats.NewManager(db, st.Identity)
		opt.StatsDB, opt.StatsManager = db, manager
		background.Go(func() { manager.Run(ctx) })
	}
	background.Go(func() { svc.Run(ctx) })
	opt.AIContext, opt.StartAI = ctx, background.Go

	srv := &http.Server{
		Handler:           httpapi.New(opt),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()
	slog.Info("listening", "address", ln.Addr().String(), "data", data)
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	stop()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = errors.Join(err, srv.Shutdown(shutdown))
	background.Wait() // Join the final flush before closing either database.
	return err
}

func setPassword(data, user string) error {
	password, err := readPassword()
	if err != nil {
		return err
	}
	st, err := store.Open(data)
	if err != nil {
		return err
	}
	if err := errors.Join(httpapi.SetPassword(st, user, password), st.Close()); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "已设置账号 %s，之前的登录全部失效。\n", user)
	return nil
}

// readPassword asks twice on a terminal, otherwise it reads one line.
func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return "", errors.Join(errors.New("没有读到密码"), err)
		}
		return line, nil
	}
	ask := func(label string) (string, error) {
		fmt.Fprint(os.Stderr, label)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	first, err := ask("新密码（至少 10 个字符）：")
	if err != nil {
		return "", err
	}
	second, err := ask("再输入一次：")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errors.New("两次输入不一致")
	}
	return first, nil
}
