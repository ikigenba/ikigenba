package linux

import (
	"math"
	"testing"
)

var _ struct {
	UserHigh, UserMax, UserSwap, AccountHigh, AccountMax, AccountSwap int64
} = Limits{}

func TestSliceLimits(t *testing.T) {
	// R-HYVT-5M8X R-I03P-JDZM
	floor := Limits{1 << 30, 3 << 29, 1 << 29, 2 << 30, 3 << 30, 1 << 30}
	cases := []struct {
		memory int64
		want   Limits
	}{
		{-1, floor},
		{0, floor},
		{7, Limits{1 << 30, 3 << 29, 1 << 29, 3, 3, 1 << 30}},
		{3978153984, Limits{1 << 30, 3 << 29, 1 << 29, 1989076992, 2983615488, 1 << 30}},
		{16<<30 + 25, Limits{2<<30 + 3, 3<<30 + 4, 1<<30 + 1, 4<<30 + 6, 6<<30 + 8, 2<<30 + 2}},
		{16 << 30, Limits{2 << 30, 3 << 30, 1 << 30, 4 << 30, 6 << 30, 2 << 30}},
		{math.MaxInt64, Limits{
			1_152_921_504_606_846_975, 1_729_382_256_910_270_462, 576_460_752_303_423_487,
			2_305_843_009_213_693_950, 3_458_764_513_820_540_924, 1_152_921_504_606_846_974,
		}},
	}
	for _, tc := range cases {
		if got := SliceLimits(tc.memory); got != tc.want {
			t.Errorf("SliceLimits(%d) = %+v, want %+v", tc.memory, got, tc.want)
		}
	}
}
