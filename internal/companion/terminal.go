//go:build companion && terminal

package companion

import (
	"errors"
	"os/exec"

	"github.com/Alex4386/scr01tray/internal/ptyrelay"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"github.com/creack/pty"
	"google.golang.org/grpc"
)

const terminalAvailable = true

func init() { features = append(features, "terminal") }

// OpenTerminal runs a shell on a PTY until it exits or the client hangs up.
func (s *Server) OpenTerminal(stream grpc.BidiStreamingServer[pb.OpenTerminalRequest, pb.OpenTerminalResponse]) error {
	ctx := stream.Context()
	size := &pty.Winsize{Rows: 24, Cols: 80}
	if first, err := stream.Recv(); err == nil {
		if resize := first.GetResize(); resize != nil {
			size = &pty.Winsize{Rows: uint16(resize.Rows), Cols: uint16(resize.Columns)}
		}
	} else {
		return err
	}

	if helper, ok := rootTerminal(ctx, s.config.PTYHelper, size.Rows, size.Cols); ok {
		return s.relayTerminal(stream, helper)
	}

	cmd := shellCommand(ctx)
	cmd.Env = shellEnv("TERM=xterm-256color")
	terminal, err := pty.StartWithSize(cmd, size)
	if err != nil {
		return err
	}
	defer terminal.Close()

	// Client to shell.
	go func() {
		for {
			input, err := stream.Recv()
			if err != nil {
				_ = cmd.Process.Kill()
				return
			}
			switch {
			case input.GetResize() != nil:
				r := input.GetResize()
				_ = pty.Setsize(terminal, &pty.Winsize{Rows: uint16(r.Rows), Cols: uint16(r.Columns)})
			case input.GetData() != nil:
				if _, err := terminal.Write(input.GetData()); err != nil {
					return
				}
			}
		}
	}()

	// Shell to client.
	buffer := make([]byte, 32*1024)
	for {
		n, err := terminal.Read(buffer)
		if n > 0 {
			data := append([]byte(nil), buffer[:n]...)
			if sendErr := stream.Send(&pb.OpenTerminalResponse{Output: &pb.OpenTerminalResponse_Data{Data: data}}); sendErr != nil {
				_ = cmd.Process.Kill()
				return sendErr
			}
		}
		if err != nil {
			// EOF, or EIO on Linux, once the shell has exited.
			break
		}
	}
	code := 0
	if err := cmd.Wait(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else {
			code = -1
		}
	}
	return stream.Send(&pb.OpenTerminalResponse{Output: &pb.OpenTerminalResponse_ExitCode{ExitCode: int32(code)}})
}

// relayTerminal runs the root terminal helper under su and talks to its PTY through
// pipes: input and sizes as frames, output as it comes.
func (s *Server) relayTerminal(stream grpc.BidiStreamingServer[pb.OpenTerminalRequest, pb.OpenTerminalResponse], cmd *exec.Cmd) error {
	cmd.Env = shellEnv("TERM=xterm-256color")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	frames := ptyrelay.NewWriter(stdin)

	go func() {
		defer stdin.Close()
		for {
			input, err := stream.Recv()
			if err != nil {
				_ = cmd.Process.Kill()
				return
			}
			switch {
			case input.GetResize() != nil:
				r := input.GetResize()
				_ = frames.Resize(uint16(r.Rows), uint16(r.Columns))
			case input.GetData() != nil:
				if frames.Data(input.GetData()) != nil {
					return
				}
			}
		}
	}()

	buffer := make([]byte, 32*1024)
	for {
		n, err := stdout.Read(buffer)
		if n > 0 {
			data := append([]byte(nil), buffer[:n]...)
			if sendErr := stream.Send(&pb.OpenTerminalResponse{Output: &pb.OpenTerminalResponse_Data{Data: data}}); sendErr != nil {
				_ = cmd.Process.Kill()
				return sendErr
			}
		}
		if err != nil {
			break
		}
	}
	code := 0
	if err := cmd.Wait(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else {
			code = -1
		}
	}
	return stream.Send(&pb.OpenTerminalResponse{Output: &pb.OpenTerminalResponse_ExitCode{ExitCode: int32(code)}})
}
