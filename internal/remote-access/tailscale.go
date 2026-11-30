package remoteaccess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// errNotInstalled is returned when the tailscale command isn't installed,
// which is normal on devices that haven't been set up for remote access.
var errNotInstalled = errors.New("tailscale is not installed")

// tailscaleCLI runs the tailscale command line tool.
type tailscaleCLI struct{}

// State returns Tailscale's backend state, e.g. "Running", "Stopped" or "NeedsLogin".
func (tailscaleCLI) State(ctx context.Context) (string, error) {
	// `tailscale status` can exit non-zero when Tailscale is stopped or logged
	// out, but with --json it still prints the status, so parse that first.
	out, runErr := exec.CommandContext(ctx, "tailscale", "status", "--json").Output()
	state, err := parseBackendState(out)
	if err == nil {
		return state, nil
	}
	if errors.Is(runErr, exec.ErrNotFound) {
		return "", errNotInstalled
	}
	if runErr != nil {
		return "", fmt.Errorf("tailscale status: %w", runErr)
	}
	return "", err
}

func parseBackendState(statusJSON []byte) (string, error) {
	var status struct {
		BackendState string
	}
	if err := json.Unmarshal(statusJSON, &status); err != nil {
		return "", fmt.Errorf("parsing tailscale status: %w", err)
	}
	if status.BackendState == "" {
		return "", fmt.Errorf("tailscale status has no BackendState")
	}
	return status.BackendState, nil
}

// Up brings Tailscale up. With no flags, `tailscale up` keeps the settings
// from when the device was enrolled (login server, --accept-dns=false, ...).
func (tailscaleCLI) Up(ctx context.Context) error {
	return run(ctx, "tailscale", "up")
}

// Down disconnects from the tailnet but keeps the device enrolled.
func (tailscaleCLI) Down(ctx context.Context) error {
	return run(ctx, "tailscale", "down")
}

func run(ctx context.Context, name string, args ...string) error {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return nil
}
