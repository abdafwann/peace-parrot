package message

import "testing"

func TestTrimAndValidateUTF8(t *testing.T) {
	tests := []struct {
		name, input, want string
	}{
		{"emoji", "  Halo 👋🏽  ", "Halo 👋🏽"},
		{"multiple languages", "\tSelamat 日本語 café\n", "Selamat 日本語 café"},
		{"interior spaces", "  hello  world  ", "hello  world"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := trimAndValidate(tt.input); got != tt.want {
				t.Errorf("trimAndValidate(%q) = %q; want %q", tt.input, got, tt.want)
			}
		})
	}
}
