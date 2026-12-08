package sshclient

import (
	"bytes"
	"context"
	"errors"

	"golang.org/x/crypto/ssh"
)

type CommandResult struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exit_code"`
	Truncated bool   `json:"truncated"`
}

type CommandRunner func(context.Context, string) (CommandResult, error)

func newCommandRunner(client *ssh.Client) CommandRunner {
	// Opening an SSH channel can block until the peer responds or the
	// connection closes. Bound the workers even after callers time out.
	slots := make(chan struct{}, 4)
	return func(ctx context.Context, command string) (CommandResult, error) {
		if err := ctx.Err(); err != nil {
			return CommandResult{}, err
		}
		select {
		case slots <- struct{}{}:
		default:
			return CommandResult{}, errors.New("SSH command channels are busy")
		}
		type reply struct {
			result CommandResult
			err    error
		}
		done := make(chan reply, 1)
		go func() {
			result, err := executeCommand(ctx, client, command)
			<-slots
			done <- reply{result, err}
		}()
		select {
		case <-ctx.Done():
			return CommandResult{}, ctx.Err()
		case r := <-done:
			return r.result, r.err
		}
	}
}

func executeCommand(ctx context.Context, client *ssh.Client, command string) (CommandResult, error) {
	session, err := client.NewSession()
	if err != nil {
		return CommandResult{}, err
	}
	defer session.Close()
	if err := ctx.Err(); err != nil {
		return CommandResult{}, err
	}
	stop := context.AfterFunc(ctx, func() {
		_ = session.Signal(ssh.SIGTERM)
		_ = session.Close()
	})
	defer stop()

	var stdout, stderr commandOutput
	session.Stdout, session.Stderr = &stdout, &stderr
	exitCode := 0
	if err := session.Run(command); err != nil {
		var exit *ssh.ExitError
		if !errors.As(err, &exit) {
			return CommandResult{}, err
		}
		exitCode = exit.ExitStatus()
	}
	return CommandResult{
		Stdout: stdout.buffer.String(), Stderr: stderr.buffer.String(),
		ExitCode: exitCode, Truncated: stdout.truncated || stderr.truncated,
	}, nil
}

const commandOutputLimit = 64 << 10

type commandOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (out *commandOutput) Write(p []byte) (int, error) {
	size := min(len(p), commandOutputLimit-out.buffer.Len())
	out.buffer.Write(p[:size])
	out.truncated = out.truncated || size < len(p)
	// Keep draining the stream so a large output cannot stall the command.
	return len(p), nil
}
