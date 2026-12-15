//go:build client

package core

import (
	"context"

	"github.com/Alex4386/scr01tray/internal/mms"
	"github.com/Alex4386/scr01tray/internal/model"
	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
	"google.golang.org/protobuf/proto"
)

// Text messages: the client's side. No network: the app calls these on its own
// thread, as it types.

func init() {
	handlers["messages.measure"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.MeasureSmsRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		length := model.MeasureSMS(request.Body, request.Format)
		return &pb.MeasureSmsResponse{
			Parts: int32(length.Parts), UnitsLeft: int32(length.UnitsLeft),
			Unicode: length.Unicode, TooLong: length.TooLong,
		}, nil
	}
	// What a composed MMS leaves for the images about to be added.
	handlers["messages.mmsBudget"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.MmsBudgetRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return mms.Budget(request), nil
	}
	// SMS or MMS, for the composer.
	handlers["messages.chooseKind"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.ChooseKindRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		return mms.ChooseKind(request), nil
	}
	handlers["messages.normalizeRecipient"] = func(_ context.Context, data []byte) (proto.Message, error) {
		request := &pb.NormalizeRecipientRequest{}
		if err := proto.Unmarshal(data, request); err != nil {
			return nil, err
		}
		number, err := model.NormalizeRecipient(request.Text)
		if err != nil {
			return &pb.NormalizeRecipientResponse{Error: err.Error()}, nil
		}
		return &pb.NormalizeRecipientResponse{
			Valid: true, Number: number, Display: model.FormatPhoneNumber(number), Key: model.AddressKey(number),
		}, nil
	}
}
