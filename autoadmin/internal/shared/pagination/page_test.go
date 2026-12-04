package pagination

import (
	"math"
	"testing"

	"autoadmin/internal/shared/apperror"
)

func TestNew(t *testing.T) {
	tests := []struct {
		name     string
		number   int32
		size     int32
		expected Page
	}{
		{name: "defaults invalid values", number: 0, size: 0, expected: Page{Number: 1, Size: 10, Offset: 0}},
		{name: "calculates offset", number: 3, size: 20, expected: Page{Number: 3, Size: 20, Offset: 40}},
		{name: "preserves large size", number: 2, size: 100, expected: Page{Number: 2, Size: 100, Offset: 100}},
		{name: "accepts maximum representable offset", number: 2, size: math.MaxInt32, expected: Page{Number: 2, Size: math.MaxInt32, Offset: math.MaxInt32}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actual, err := New(test.number, test.size)
			if err != nil || actual != test.expected {
				t.Fatalf("New(%d, %d) = %+v, %v; expected %+v", test.number, test.size, actual, err, test.expected)
			}
		})
	}
}

func TestNewRejectsOffsetOverflow(t *testing.T) {
	_, err := New(3, math.MaxInt32)
	if app, ok := apperror.As(err); !ok || app.Code() != apperror.CodeInvalidArgument {
		t.Fatalf("expected invalid-argument error, got %v", err)
	}
}
