//go:build client

package core

import (
	"context"

	"github.com/Alex4386/scr01tray/internal/android"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// For a client that runs adb itself: it runs the commands, the core reads them.
func init() {
	handlers["android.parseStatus"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.ParseStatusRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return android.Status(request.Battery, request.TelephonyRegistry, request.Props), nil
	}
	handlers["android.parseMessages"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.ParseMessagesRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		messages, err := android.Messages(request.Text)
		if line, denied := android.IsDenied(err); denied {
			return &pb.ParseMessagesResponse{Denied: line}, nil
		}
		return &pb.ParseMessagesResponse{Messages: messages}, err
	}
	handlers["android.parseDevices"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.ParseDevicesRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return &pb.ParseDevicesResponse{Devices: android.Devices(request.Text)}, nil
	}
	handlers["android.commands"] = func(context.Context, []byte) (proto.Message, error) {
		return &pb.AndroidCommands{
			Battery: android.BatteryCommand, TelephonyRegistry: android.RegistryCommand,
			Props: android.PropsCommand, Messages: android.MessagesCommand, ScreenOff: android.ScreenOffCommand,
		}, nil
	}
}
