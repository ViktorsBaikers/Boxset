package decode

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"hash"
	"io"
	"strconv"
	"strings"
)

// maxNZBToken bounds one lexical run of a document: the bytes between two tag
// delimiters, so a hostile single token or text run cannot grow to document
// size before the XML decoder sees it. NZB segment text is a message id, not
// article data, so the bound fits every admitted document.
const maxNZBToken = 64 << 10

// nzbReader streams an NZB through the whole-document hasher and the total and
// token bounds. It never retains a document: every byte is hashed, counted and
// then discarded.
type nzbReader struct {
	r     io.Reader
	total int64
	max   int64
	since int
	hash  hash.Hash
}

func (n *nzbReader) Read(p []byte) (int, error) {
	if n.total >= n.max {
		var probe [1]byte
		m, err := n.r.Read(probe[:])
		if m == 0 && errors.Is(err, io.EOF) {
			return 0, io.EOF
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		return 0, tooLarge(n.max, n.total+int64(m))
	}
	if remaining := n.max - n.total; int64(len(p)) > remaining {
		p = p[:remaining]
	}
	m, err := n.r.Read(p)
	if m > 0 {
		n.total += int64(m)
		_, _ = n.hash.Write(p[:m])
		for _, b := range p[:m] {
			if b == '<' || b == '>' {
				n.since = 0
				continue
			}
			n.since++
			if n.since > maxNZBToken {
				return m, invalid("token_too_large")
			}
		}
	}
	if err != nil {
		return m, err
	}
	return m, nil
}

// NZB validates one NZB document and returns its manifest. The document is read
// as a stream: total size, per-token size and the whole decoded digest are
// bounded and computed without retaining the document. DTDs and external
// entities are refused, so the validator never resolves a network or local
// resource.
func NZB(r io.Reader, max int64) (Manifest, error) {
	limit, err := clamp(max, MaxNZBBytes)
	if err != nil {
		return Manifest{}, err
	}
	body := &nzbReader{r: r, max: limit, hash: sha256.New()}
	decoder := xml.NewDecoder(body)
	depth := 0
	rootSeen := false
	rootClosed := false
	files := 0
	segments := 0
	currentFileSegments := 0
	currentSegmentText := 0
	inSegment := false
	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return Manifest{}, normalize(err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			if rootClosed {
				return Manifest{}, invalid("trailing_element")
			}
			if depth == 0 {
				if t.Name.Local != "nzb" {
					return Manifest{}, invalid("root_not_nzb")
				}
				rootSeen = true
			}
			depth++
			if depth > 128 {
				return Manifest{}, invalid("depth_exceeded")
			}
			switch t.Name.Local {
			case "file":
				if depth == 2 {
					files++
					currentFileSegments = 0
				}
			case "segment":
				if !validSegment(t.Attr) {
					return Manifest{}, invalid("segment_shape")
				}
				segments++
				currentFileSegments++
				inSegment = true
				currentSegmentText = 0
			}
		case xml.EndElement:
			if depth == 0 {
				return Manifest{}, invalid("unbalanced")
			}
			switch t.Name.Local {
			case "segment":
				if !inSegment || currentSegmentText == 0 {
					return Manifest{}, invalid("segment_empty")
				}
				inSegment = false
			case "file":
				if depth == 2 && currentFileSegments == 0 {
					return Manifest{}, invalid("file_without_segments")
				}
			}
			depth--
			if depth == 0 {
				rootClosed = true
			}
		case xml.CharData:
			if rootClosed {
				if len(bytes.TrimSpace(t)) != 0 {
					return Manifest{}, invalid("trailing_text")
				}
				continue
			}
			if inSegment && len(bytes.TrimSpace(t)) != 0 {
				currentSegmentText += len(t)
			}
		case xml.Directive:
			return Manifest{}, invalid("directive")
		}
	}
	if !rootSeen || !rootClosed || depth != 0 {
		return Manifest{}, invalid("incomplete")
	}
	if files == 0 || segments == 0 {
		return Manifest{}, invalid("empty")
	}
	return Manifest{
		Kind:      "nzb",
		SizeBytes: body.total,
		SHA256:    hex.EncodeToString(body.hash.Sum(nil)),
	}, nil
}

// validSegment reports whether one segment declares the positive integer byte
// count Common §5 requires. A missing or malformed count refuses the whole
// document rather than a single segment.
func validSegment(attrs []xml.Attr) bool {
	for _, attr := range attrs {
		if attr.Name.Local != "bytes" {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(attr.Value), 10, 64)
		return err == nil && n > 0
	}
	return false
}
