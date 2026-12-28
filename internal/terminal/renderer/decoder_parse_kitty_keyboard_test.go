package uv

import (
	"reflect"
	"testing"
)

func TestParseKittyKeyboardComponents(t *testing.T) {
	tests := []struct {
		name string
		seq  string
		want Event
	}{
		{
			name: "printable base code also overrides shifted code",
			seq:  "\x1b[97:65:113;2u",
			want: KeyPressEvent{Code: 'a', ShiftedCode: 'q', BaseCode: 'q', Mod: ModShift, Text: "q"},
		},
		{
			name: "nonprintable base code leaves shifted code",
			seq:  "\x1b[97:65:9;2u",
			want: KeyPressEvent{Code: 'a', ShiftedCode: 'A', Mod: ModShift, Text: "A"},
		},
		{
			name: "unmodified fallback uses primary code",
			seq:  "\x1b[97:65:113;129u",
			want: KeyPressEvent{Code: 'a', ShiftedCode: 'q', BaseCode: 'q', Mod: ModNumLock, Text: "a"},
		},
		{
			name: "explicit text with control modifier and release",
			seq:  "\x1b[97;5:3;65:0::229u",
			want: KeyReleaseEvent{Code: 'a', Mod: ModCtrl, Text: "Aå"},
		},
		{
			name: "extra subparameters and components are ignored",
			seq:  "\x1b[97:65:9:120;2:2:3;66;67u",
			want: KeyPressEvent{Code: 'a', ShiftedCode: 'A', Mod: ModShift, IsRepeat: true, Text: "B"},
		},
		{
			name: "missing modifiers retain legacy control mapping",
			seq:  "\x1b[1;:2;0u",
			want: KeyPressEvent{Code: 'a', Mod: ModCtrl, IsRepeat: true},
		},
		{
			name: "invalid codepoints use replacement rune",
			seq:  "\x1b[1114112;;55296:98u",
			want: KeyPressEvent{Code: '\uFFFD', Text: "\uFFFDb"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var d EventDecoder
			n, got := d.Decode([]byte(tt.seq))
			if n != len(tt.seq) || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Decode(%q) = (%d, %#v), want (%d, %#v)", tt.seq, n, got, len(tt.seq), tt.want)
			}
		})
	}
}
