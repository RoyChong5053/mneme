package engine

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// The vault files UTF-8 text and nothing else, so every inbound file — an HTTP
// upload, a folder import — has to answer the same question before it is
// allowed in. The answer has to be a fact rather than a guess: bytes either
// are valid UTF-8 or they are not, and only UTF-16 announces itself with a BOM.
//
// Nothing here converts anything. A file in another encoding is refused with
// the reason spelled out and the one command that would fix it; converting is
// the sender's job, because a vault whose bodies differ from the files that
// produced them can no longer be audited against them.

// TextKind is what an inbound buffer actually is.
type TextKind int

const (
	// TextUTF8 is valid UTF-8 text: the only kind the vault files.
	TextUTF8 TextKind = iota
	// TextUTF16LE and TextUTF16BE are UTF-16 text. They are perfectly
	// readable, but they are not UTF-8 and are refused. Only a BOM proves
	// this: see the note on ClassifyText for why the BOM-free case is not
	// guessed at.
	TextUTF16LE
	TextUTF16BE
	// TextNotUTF8 has no NUL bytes and is not valid UTF-8. Which codepage it
	// is cannot be known from the bytes alone, so the refusal states the fact
	// ("not valid UTF-8") and names the usual suspects as a hint, not a
	// verdict. GBK and GB18030 are the ones that matter here: they are what
	// Chinese text files arrive as, and they are silent about themselves.
	TextNotUTF8
	// TextBinary is not text: NUL bytes are present, or the data is not text
	// at all.
	TextBinary
)

// String names the kind for logs and error messages.
func (k TextKind) String() string {
	switch k {
	case TextUTF8:
		return "utf-8"
	case TextUTF16LE:
		return "utf-16le"
	case TextUTF16BE:
		return "utf-16be"
	case TextNotUTF8:
		return "not-utf-8"
	case TextBinary:
		return "binary"
	}
	return "unknown"
}

// ClassifyText reports what a buffer is. It never modifies the data.
//
// UTF-16 is recognised by its BOM and by nothing else, deliberately. Without
// one there is no proof available: the byte order can only be inferred from
// where the NUL bytes happen to fall, and a short binary sample can satisfy
// any such inference by luck — one stray NUL at an odd offset is enough to
// read a truncated PDF as a UTF-16LE book. A wrong guess is worse than no
// guess, because it hands back an iconv command that produces mojibake. So a
// BOM-free UTF-16 file is refused as binary, and the refusal says so.
func ClassifyText(data []byte) TextKind {
	// A BOM is definitive: 0xFF and 0xFE are not legal UTF-8 lead bytes, so
	// no valid UTF-8 document can start with either pair.
	if len(data) >= 2 {
		switch {
		case data[0] == 0xFF && data[1] == 0xFE:
			return TextUTF16LE
		case data[0] == 0xFE && data[1] == 0xFF:
			return TextUTF16BE
		}
	}
	// NUL is a legal UTF-8 byte (it encodes U+0000), so checking validity on
	// its own would let UTF-16 through: the ASCII half of a UTF-16 document
	// is "<byte> 00", which decodes as perfectly good UTF-8. NUL is what
	// gives UTF-16 away, and it is also what real binaries are full of. The
	// whole buffer is searched rather than a first few kilobytes, so the
	// vault's invariant holds for the file and not just for its opening.
	if bytes.IndexByte(data, 0) >= 0 {
		return TextBinary
	}
	// Validity is a fact, not a heuristic: utf8.Valid reports whether every
	// byte sequence decodes. GBK and Big5 text has no NUL bytes and fails
	// here, which is the case that used to slip into the vault unreadable.
	if utf8.Valid(data) {
		return TextUTF8
	}
	return TextNotUTF8
}

// Refusal is the error for a file that cannot be filed: what the bytes are,
// and the command that would turn them into something the vault accepts. The
// name appears in the command so the line can be copy-pasted as it stands,
// and nowhere else, so a caller that already prefixes the file name (the
// import report does) does not end up repeating it three times.
func Refusal(name string, kind TextKind) error {
	in, out := shellQuote(name), shellQuote(utf8OutName(name))
	switch kind {
	case TextUTF16LE:
		return fmt.Errorf("not UTF-8: UTF-16LE text, and the vault files UTF-8 only; convert it first: iconv -f UTF-16LE -t UTF-8 %s > %s", in, out)
	case TextUTF16BE:
		return fmt.Errorf("not UTF-8: UTF-16BE text, and the vault files UTF-8 only; convert it first: iconv -f UTF-16BE -t UTF-8 %s > %s", in, out)
	case TextNotUTF8:
		return fmt.Errorf("not UTF-8: not valid UTF-8, and the vault files UTF-8 only; it is most likely a legacy codepage (GBK, GB18030 or Big5), so try: iconv -f GB18030 -t UTF-8 %s > %s", in, out)
	case TextBinary:
		return fmt.Errorf("binary: not UTF-8 text, and the vault files UTF-8 text only; this is binary data (PDF, EPUB, DOCX, images), or a UTF-16 file saved without a BOM")
	}
	return fmt.Errorf("not UTF-8")
}

// utf8OutName is the name a converted file should get: the same stem with the
// encoding spelled out, so the original is never overwritten by its own fix.
func utf8OutName(name string) string {
	ext := filepath.Ext(name)
	if ext == "" {
		return name + ".utf8.txt"
	}
	return strings.TrimSuffix(name, ext) + ".utf8" + ext
}

// shellQuote wraps a name for the iconv command in the refusal message. The
// command is a suggestion, never executed, but it has to survive being
// pasted: every one of these filenames contains a space or a CJK character.
func shellQuote(s string) string {
	if s == "" {
		return `""`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
