package asr

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// spmSpace is the SentencePiece word-boundary marker (U+2581).
const spmSpace = "▁"

// Vocab maps token ids to their textual pieces.
type Vocab struct {
	pieces  []string
	blankID int
}

// LoadVocab reads a NeMo-exported vocab.txt whose lines are "<piece> <id>".
// The blank symbol is the highest id in the file.
func LoadVocab(path string) (*Vocab, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open vocab: %w", err)
	}
	defer f.Close()

	byID := map[int]string{}
	maxID := -1
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for line := 1; sc.Scan(); line++ {
		text := sc.Text()
		if strings.TrimSpace(text) == "" {
			continue
		}
		// Split on the LAST space: the piece itself may be a space-like symbol.
		cut := strings.LastIndexByte(text, ' ')
		if cut < 0 {
			return nil, fmt.Errorf("vocab line %d: missing id separator: %q", line, text)
		}
		id, err := strconv.Atoi(text[cut+1:])
		if err != nil {
			return nil, fmt.Errorf("vocab line %d: bad id: %w", line, err)
		}
		if _, dup := byID[id]; dup {
			return nil, fmt.Errorf("vocab line %d: duplicate id %d", line, id)
		}
		byID[id] = text[:cut]
		if id > maxID {
			maxID = id
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read vocab: %w", err)
	}
	if maxID < 0 {
		return nil, fmt.Errorf("vocab %s is empty", path)
	}

	pieces := make([]string, maxID+1)
	for id, piece := range byID {
		pieces[id] = piece
	}
	return &Vocab{pieces: pieces, blankID: maxID}, nil
}

// Size is the number of ids, including the blank.
func (v *Vocab) Size() int { return len(v.pieces) }

// BlankID is the transducer blank symbol.
func (v *Vocab) BlankID() int { return v.blankID }

// Decode turns a token id sequence into text, honouring SentencePiece word
// boundaries and dropping control tokens such as <|en|> or <pad>.
func (v *Vocab) Decode(tokens []int) string {
	var b strings.Builder
	for _, id := range tokens {
		if id < 0 || id >= len(v.pieces) {
			continue
		}
		piece := v.pieces[id]
		if isControlPiece(piece) {
			continue
		}
		if rest, ok := strings.CutPrefix(piece, spmSpace); ok {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(rest)
			continue
		}
		b.WriteString(piece)
	}
	return strings.TrimSpace(b.String())
}

func isControlPiece(piece string) bool {
	switch piece {
	case "", "<unk>", "<pad>", "<blk>":
		return true
	}
	// Language / task tags such as <|en|>, <|nospeech|>, <|endoftext|>.
	return strings.HasPrefix(piece, "<|") && strings.HasSuffix(piece, "|>")
}
