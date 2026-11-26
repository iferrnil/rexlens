package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// copyToClipboard writes text to the OS clipboard using native commands within ctx.
func copyToClipboard(ctx context.Context, text string) error {
	if text == "" {
		return errors.New("nothing to copy")
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "pbcopy")
	case "linux":
		cmd = findLinuxClipboardCmd(ctx)
		if cmd == nil {
			return errors.New("clipboard tool not found (install wl-copy, xclip, or xsel)")
		}
	default:
		return fmt.Errorf("clipboard copy unsupported on %s", runtime.GOOS)
	}

	cmd.Stdin = strings.NewReader(text)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("copying to clipboard (%s): %w", msg, err)
		}
		return fmt.Errorf("copying to clipboard: %w", err)
	}
	return nil
}

func findLinuxClipboardCmd(ctx context.Context) *exec.Cmd {
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		if wl, err := exec.LookPath("wl-copy"); err == nil {
			return exec.CommandContext(ctx, wl)
		}
	}
	if os.Getenv("DISPLAY") != "" {
		if xc, err := exec.LookPath("xclip"); err == nil {
			return exec.CommandContext(ctx, xc, "-selection", "clipboard")
		}
		if xs, err := exec.LookPath("xsel"); err == nil {
			return exec.CommandContext(ctx, xs, "--clipboard", "--input")
		}
	}
	return nil
}
