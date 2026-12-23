package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// unresponsiveLSPServerEnv makes the re-executed test binary act as a
	// server that completes the handshake, then ignores everything.
	unresponsiveLSPServerEnv = "DOCKER_AGENT_LSP_TEST_UNRESPONSIVE_SERVER"
	// unresponsiveLSPAliveEnv names a file whose removal ends the fake processes.
	unresponsiveLSPAliveEnv = "DOCKER_AGENT_LSP_TEST_ALIVE_FILE"
)

func runUnresponsiveLSPServer(mode string) {
	switch mode {
	case "wrapper":
		// The child inherits the pipes and survives the server's death.
		child := exec.Command(os.Args[0]) //nolint:noctx // runs from TestMain, no test context
		child.Env = append(os.Environ(), unresponsiveLSPServerEnv+"=child")
		child.Dir = os.TempDir()
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(1)
		}
		answerInitialize()
	case "server":
		answerInitialize()
	}

	for range 3000 {
		if _, err := os.Stat(os.Getenv(unresponsiveLSPAliveEnv)); err != nil {
			return
		}
		time.Sleep(10 * time.Millisecond) //nolint:forbidigo // fake server process, polling for the test to end
	}
}

func answerInitialize() {
	body, err := readFramedMessage(bufio.NewReader(os.Stdin))
	if err != nil {
		os.Exit(1)
	}
	var req struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(body, &req)
	resp, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      req.ID,
		"result":  map[string]any{"capabilities": map[string]any{}},
	})
	_ = writeFramedMessage(os.Stdout, resp)
}

func TestLSPTool_StopKillsUnresponsiveServer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		mode     string
		inFlight bool
	}{
		{name: "shutdown ignored", mode: "server"},
		{name: "request in flight", mode: "server", inFlight: true},
		{name: "child keeps the pipes open", mode: "wrapper"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			alive := filepath.Join(t.TempDir(), "alive")
			require.NoError(t, os.WriteFile(alive, nil, 0o600))
			t.Cleanup(func() { _ = os.Remove(alive) })

			env := []string{unresponsiveLSPServerEnv + "=" + tc.mode, unresponsiveLSPAliveEnv + "=" + alive}
			tool := New(os.Args[0], nil, env, t.TempDir())
			tool.handler.shutdownTimeout = 50 * time.Millisecond
			require.NoError(t, tool.Start(t.Context()))
			cmd := tool.handler.cmd

			if tc.inFlight {
				tool.handler.mu.Lock()
				go func() {
					defer tool.handler.mu.Unlock()
					_, _ = tool.handler.sendRequestLocked("textDocument/hover", nil)
				}()
			}

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			require.NoError(t, tool.Stop(ctx))
			assert.NotNil(t, cmd.ProcessState, "the server process must be reaped")
		})
	}
}
