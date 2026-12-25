package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/metacubex/mihomo/config"
	"github.com/metacubex/mihomo/constant"
	_ "github.com/metacubex/mihomo/hub/executor" // wires the hooks config.Parse relies on
	"github.com/metacubex/mihomo/log"
)

const validateTimeout = 30 * time.Second

// Validate checks a finished config the way a client would load it. mihomo
// changes process-wide state while parsing, so this runs `exe validate <dir>`.
func Validate(ctx context.Context, exe, geoDir string, cfg []byte) error {
	ctx, cancel := context.WithTimeout(ctx, validateTimeout)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, exe, "validate", geoDir)
	cmd.Stdin = bytes.NewReader(cfg)
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return errors.New("校验超时")
	}
	if err == nil {
		return nil
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return errors.New(msg)
	}
	return fmt.Errorf("校验程序异常退出：%w", err)
}

// ValidateMain is the body of the child process started by Validate.
func ValidateMain(r io.Reader, geoDir string) error {
	cfg, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	constant.SetHomeDir(geoDir)
	raw, err := config.UnmarshalRawConfig(cfg)
	if err != nil {
		return err
	}
	raw.LogLevel = log.SILENT
	raw.GeoXUrl = config.RawGeoXUrl{} // missing geodata must fail, not download
	_, err = config.ParseRawConfig(raw)
	return err
}
