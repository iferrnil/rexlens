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
	"time"
)

// copyToClipboard writes text to the OS clipboard using native commands within ctx.
func copyToClipboard(ctx context.Context, text string) error {
	if text == "" {
		return errors.New("nothing to copy")
	}

	var cmd *exec.Cmd
	captureStderr := true
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "pbcopy")
	case "linux":
		cmd = findLinuxClipboardCmd(ctx)
		if cmd == nil {
			return errors.New("clipboard tool not found (install wl-copy, xclip, or xsel)")
		}
		// Linux clipboard utilities (xclip/wl-copy) fork a background selection holder that
		// inherits stdio pipes; leaving Stderr nil avoids blocking cmd.Wait() on pipe EOF.
		captureStderr = false
	default:
		return fmt.Errorf("clipboard copy unsupported on %s", runtime.GOOS)
	}

	cmd.Stdin = strings.NewReader(text)
	cmd.WaitDelay = 500 * time.Millisecond
	var stderr bytes.Buffer
	if captureStderr {
		cmd.Stderr = &stderr
	}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("copying to clipboard (%s): %w", msg, err)
		}
		return fmt.Errorf("copying to clipboard: %w", err)
	}
	return nil
}

// supportsOSC52Clipboard reports whether the outer terminal / multiplexer reliably
// handles OSC 52 clipboard writes (including remote Rex Server / SSH sessions).
func supportsOSC52Clipboard() bool {
	if isInsideRex() || os.Getenv("SSH_TTY") != "" || os.Getenv("SSH_CONNECTION") != "" || os.Getenv("KITTY_WINDOW_ID") != "" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TERM_PROGRAM"))) {
	case "rex", "ghostty", "iterm.app", "wezterm", "alacritty", "kitty", "vscode", "warpterminal":
		return true
	default:
		return false
	}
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
