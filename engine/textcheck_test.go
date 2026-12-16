package engine

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf16"
)

// utf16Bytes encodes s as UTF-16 in the given byte order, without a BOM.
func utf16Bytes(s string, be bool) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(units)*2)
	for _, u := range units {
		if be {
			out = append(out, byte(u>>8), byte(u))
		} else {
			out = append(out, byte(u), byte(u>>8))
		}
	}
	return out
}

// withBOM puts a byte-order mark in front of already-encoded UTF-16.
func withBOM(body []byte, be bool) []byte {
	if be {
		return append([]byte{0xFE, 0xFF}, body...)
	}
	return append([]byte{0xFF, 0xFE}, body...)
}

// The gate every inbound file passes. Each case is a shape that really turns
// up: a Windows-saved book, a codepage file from a download site, a PDF that
// was uploaded by mistake.
func TestClassifyText(t *testing.T) {
	book := "不焦虑了\r\n第一章\r\n"
	tests := []struct {
		name string
		data []byte
		want TextKind
	}{
		{"ascii", []byte("hello world\n"), TextUTF8},
		{"utf-8 chinese", []byte("你好，世界\n"), TextUTF8},
		{"utf-8 with bom", append([]byte{0xEF, 0xBB, 0xBF}, []byte("你好\n")...), TextUTF8},
		{"utf-16le with bom", withBOM(utf16Bytes(book, false), false), TextUTF16LE},
		{"utf-16be with bom", withBOM(utf16Bytes(book, true), true), TextUTF16BE},
		// 你 in GBK. No NUL bytes, and not valid UTF-8: the silent case.
		{"gbk chinese", []byte{0xC4, 0xE3, 0xBA, 0xC3, 0x0D, 0x0A}, TextNotUTF8},
		{"big5 chinese", []byte{0xA4, 0x4A, 0xA4, 0xF7}, TextNotUTF8},
		// A truncated PDF header, then binary. Note the single NUL at an odd
		// offset: enough to fool any guesswork about byte order, which is why
		// a BOM-free file is never called UTF-16.
		{"pdf", append([]byte("%PDF-1.7\n%\xc2\xe5\xec\xdf\n"), 0x00, 0x01, 0x02), TextBinary},
		{"nul bytes", []byte("a\x00b\x00\x00c\x00"), TextBinary},
		{"empty", nil, TextUTF8},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyText(tc.data); got != tc.want {
				t.Errorf("ClassifyText() = %v, want %v", got, tc.want)
			}
		})
	}
}

// NUL is a legal UTF-8 byte, so checking validity alone would let a UTF-16
// file through: its ASCII half is "<byte> 00", which decodes as good UTF-8.
// The NUL search therefore covers the whole buffer, not just the opening.
func TestClassifyTextFindsNulAnywhereInTheFile(t *testing.T) {
	data := append(bytes.Repeat([]byte("a"), 9000), 0)
	if got := ClassifyText(data); got != TextBinary {
		t.Errorf("ClassifyText() = %v, want binary", got)
	}
}

// A large file is checked as a whole, so a multi-byte rune near the end is
// not sliced in half and mistaken for a broken file.
func TestClassifyTextRuneNearTheEndOfALargeFile(t *testing.T) {
	data := append(bytes.Repeat([]byte("a"), 9000), []byte("你")...)
	if got := ClassifyText(data); got != TextUTF8 {
		t.Errorf("ClassifyText() = %v, want utf-8", got)
	}
}

// A refusal has to say what the bytes are and hand back a command that works.
// The old "binary files are not filed" said neither, which is why a perfectly
// good UTF-16 book looked like a corrupt upload.
func TestRefusalNamesTheCauseAndTheFix(t *testing.T) {
	tests := []struct {
		kind TextKind
		want []string
	}{
		{TextUTF16LE, []string{"not UTF-8", "UTF-16LE", "iconv -f UTF-16LE -t UTF-8", "'book.txt'", "'book.utf8.txt'"}},
		{TextUTF16BE, []string{"not UTF-8", "UTF-16BE", "iconv -f UTF-16BE -t UTF-8"}},
		{TextNotUTF8, []string{"not valid UTF-8", "GBK", "iconv -f GB18030 -t UTF-8"}},
		{TextBinary, []string{"binary", "without a BOM"}},
	}
	for _, tc := range tests {
		t.Run(tc.kind.String(), func(t *testing.T) {
			msg := Refusal("book.txt", tc.kind).Error()
			for _, want := range tc.want {
				if !strings.Contains(msg, want) {
					t.Errorf("refusal is missing %q:\n%s", want, msg)
				}
			}
			if strings.Contains(msg, "binary files are not filed") {
				t.Error("the old unhelpful wording is still there")
			}
		})
	}
}

// A filename with a space or a CJK character has to survive being pasted into
// a shell, which is the whole point of printing the command.
func TestRefusalQuotesTheFilename(t *testing.T) {
	msg := Refusal("不焦虑了.txt", TextUTF16LE).Error()
	if !strings.Contains(msg, "'不焦虑了.txt'") {
		t.Errorf("filename is not quoted for the shell:\n%s", msg)
	}
	if !strings.Contains(msg, "'不焦虑了.utf8.txt'") {
		t.Errorf("the converted name should keep the extension:\n%s", msg)
	}
}
