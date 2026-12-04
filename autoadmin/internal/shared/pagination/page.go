package pagination

import (
	"math"

	"autoadmin/internal/shared/apperror"
)

const DefaultSize = 10

type Page struct {
	Number int32
	Size   int32
	Offset int32
}

func New(number, size int32) (Page, error) {
	if number < 1 {
		number = 1
	}
	if size < 1 {
		size = DefaultSize
	}
	// SQL offsets use int32 even when the requested page size is not capped.
	offset := int64(number-1) * int64(size)
	if offset > math.MaxInt32 {
		return Page{}, apperror.New(apperror.CodeInvalidArgument, "page 与 page_size 计算出的分页偏移量超出支持范围")
	}
	return Page{Number: number, Size: size, Offset: int32(offset)}, nil
}
