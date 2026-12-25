package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as the validator child process, as cmd/subhub does.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "print-check" {
		_, _, _ = ParseSubscription([]byte("vless://11111111-1111-1111-1111-111111111111@a.example.com?type=ws#x\nvless://secret@a.example.com:443?type=ws&ed=x#y\n"))
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == "validate" {
		if err := ValidateMain(os.Stdin, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const node = "- {name: a, type: ss, server: example.com, port: 1, cipher: aes-128-gcm, password: x}\n"

func TestValidate(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, config, wantErr string }{
		{"valid", "proxies:\n" + node + "proxy-groups:\n- {name: G, type: select, proxies: [a]}\nrules: ['DOMAIN,x.example.com,G', 'MATCH,DIRECT']\n", ""},
		{"empty group", "proxies:\n" + node + "proxy-groups:\n- {name: G, type: select, proxies: []}\n", "G"},
		{"cycle", "proxy-groups:\n- {name: G, type: select, proxies: [H]}\n- {name: H, type: select, proxies: [G]}\n", "loop"},
		{"duplicate", "proxies:\n" + node + node, "duplicate"},
		{"missing group", "rules: ['DOMAIN,x.example.com,NOPE']\n", "NOPE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(context.Background(), exe, t.TempDir(), []byte(tc.config))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want mention of %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "level=") {
				t.Fatalf("mihomo log lines leaked into the message: %v", err)
			}
		})
	}
}

func TestValidateStopsAHungChild(t *testing.T) {
	script := filepath.Join(t.TempDir(), "hang")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := Validate(ctx, script, t.TempDir(), nil); err == nil {
		t.Fatal("expected timeout error")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

// A geodata rule without its data file must fail fast instead of downloading.
func TestValidateNeverDownloadsGeodata(t *testing.T) {
	exe, _ := os.Executable()
	dir := t.TempDir()
	err := Validate(context.Background(), exe, dir, []byte("rules: ['GEOIP,CN,DIRECT', 'MATCH,DIRECT']\n"))
	if err == nil {
		t.Fatal("expected an error for missing geodata")
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 0 {
		t.Fatalf("validator wrote %v", files)
	}
}
