//go:build companion && root

package companion

import (
	"bufio"
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"strings"

	"github.com/Alex4386/scr01tray/internal/rtprelay"
)

// startVoiceHelper runs `helper voice` under su. Closing its stdin is the only
// control: the app's uid cannot signal a root process.
func startVoiceHelper(ctx context.Context, helper string) (*rtprelay.Client, error) {
	if helper == "" {
		return nil, errors.New("no voice helper in this build")
	}
	if _, err := os.Stat(helper); err != nil {
		return nil, errors.New("the voice helper is missing")
	}
	if !hasRoot(ctx) {
		return nil, errors.New("no root")
	}
	var cmd *exec.Cmd
	if os.Geteuid() == 0 {
		cmd = exec.Command(helper, "voice")
	} else {
		cmd = exec.Command(suPath, "-c", "exec '"+strings.ReplaceAll(helper, "'", "'\\''")+"' voice")
	}
	cmd.Env = shellEnv()

	// Pipes of our own: cmd.Wait closes the ones it makes, which could cut off reads.
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		closeAll(inR, inW)
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		closeAll(inR, inW, outR, outW)
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	if err := cmd.Start(); err != nil {
		closeAll(inR, inW, outR, outW, errR, errW)
		return nil, err
	}
	closeAll(inR, outW, errW)

	go func() {
		defer errR.Close()
		lines := bufio.NewScanner(errR)
		for n := 0; lines.Scan(); n++ {
			if n < 5 {
				log.Printf("voice helper: %s", lines.Text())
			}
		}
	}()
	go func() { _ = cmd.Wait() }()
	client := rtprelay.NewClient(inW, outR)
	go func() {
		<-client.Done()
		_ = outR.Close()
	}()
	return client, nil
}

func closeAll(files ...*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}
