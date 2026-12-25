// Command subhub aggregates proxy subscriptions behind fixed links.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"subhub/internal/core"
	"subhub/internal/httpapi"
	"subhub/internal/service"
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
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	st, err := store.Open(data)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	svc := service.New(service.Options{Store: st, Dir: data, Exe: exe})
	background := make(chan struct{})
	go func() {
		defer close(background)
		svc.Run(ctx)
	}()

	srv := &http.Server{
		Addr:              listen,
		Handler:           httpapi.New(httpapi.Options{Service: svc, Store: st, Web: web.Files(), TrustedProxies: proxies}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	slog.Info("listening", "address", listen, "data", data)
	select {
	case err := <-failed:
		stop()
		<-background
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdown)
	<-background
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
