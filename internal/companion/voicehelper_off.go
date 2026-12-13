//go:build companion && !root

package companion

import (
	"context"
	"errors"

	"github.com/Alex4386/scr01tray/internal/rtprelay"
)

func startVoiceHelper(context.Context, string) (*rtprelay.Client, error) {
	return nil, errors.New("call audio needs the root build")
}
