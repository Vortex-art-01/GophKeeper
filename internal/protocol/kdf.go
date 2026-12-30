package protocol

import (
	"fmt"
	"math"

	pb "github.com/Vortex-art-01/GophKeeper/internal/proto/gophkeeper/v1"
	"github.com/Vortex-art-01/GophKeeper/internal/vaultcrypto"
)

// KDFToProto переводит параметры вывода ключей в сообщение протокола.
func KDFToProto(params vaultcrypto.KDFParams) *pb.KDFParams {
	return &pb.KDFParams{
		Salt:      params.Salt,
		Time:      params.Time,
		MemoryKib: params.Memory,
		Threads:   uint32(params.Threads),
	}
}

// KDFFromProto восстанавливает параметры вывода ключей из сообщения протокола и
// проверяет их. Недопустимым параметрам соответствует
// [vaultcrypto.ErrInvalidKDFParams].
func KDFFromProto(message *pb.KDFParams) (vaultcrypto.KDFParams, error) {
	if message.GetThreads() > math.MaxUint8 {
		return vaultcrypto.KDFParams{}, fmt.Errorf("%w: число потоков %d", vaultcrypto.ErrInvalidKDFParams, message.GetThreads())
	}

	params := vaultcrypto.KDFParams{
		Salt:    message.GetSalt(),
		Time:    message.GetTime(),
		Memory:  message.GetMemoryKib(),
		Threads: uint8(message.GetThreads()),
	}

	if err := params.Validate(); err != nil {
		return vaultcrypto.KDFParams{}, err
	}

	return params, nil
}
