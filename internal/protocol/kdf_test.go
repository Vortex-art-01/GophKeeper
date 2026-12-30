package protocol_test

import (
	"bytes"
	"errors"
	"testing"

	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

func TestKDFRoundTrip(t *testing.T) {
	want := vaultcrypto.NewKDFParams()

	got, err := protocol.KDFFromProto(protocol.KDFToProto(want))
	if err != nil {
		t.Fatalf("KDFFromProto() returned error: %v", err)
	}

	if !bytes.Equal(got.Salt, want.Salt) || got.Time != want.Time || got.Memory != want.Memory || got.Threads != want.Threads {
		t.Errorf("round trip gives %+v, want %+v", got, want)
	}
}

func TestKDFFromProtoRejects(t *testing.T) {
	overflow := protocol.KDFToProto(vaultcrypto.NewKDFParams())
	// После приведения к uint8 получилось бы допустимое значение 4.
	overflow.Threads = 256 + 4

	for name, message := range map[string]*pb.KDFParams{
		"нет параметров":           nil,
		"пустые параметры":         {},
		"переполнение при потоках": overflow,
	} {
		if _, err := protocol.KDFFromProto(message); !errors.Is(err, vaultcrypto.ErrInvalidKDFParams) {
			t.Errorf("%s: error = %v, want ErrInvalidKDFParams", name, err)
		}
	}
}
