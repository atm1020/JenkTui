package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/atm1020/jenktui/dev/driver"
)

type inspectFrame struct {
	*driver.Frame
	artifact inspectArtifact
	styled   bool
}

func (b *inspectBundle) frame(name string) (inspectFrame, error) {
	base := "screens/" + name
	data, a, err := b.artifact(base + ".ansi")
	styled := err == nil
	if errors.Is(err, errMissingObservation) {
		data, a, err = b.artifact(base + ".txt")
	}
	if err != nil {
		return inspectFrame{}, err
	}
	if a.Truncated || len(data) == 0 {
		return inspectFrame{}, fmt.Errorf("%w: %s is empty or truncated", errMissingObservation, a.Path)
	}
	f, err := parseInspectFrame(string(data), styled)
	if err != nil {
		return inspectFrame{}, fmt.Errorf("%s: %w", a.Path, err)
	}
	return inspectFrame{Frame: f, artifact: a, styled: styled}, nil
}

var inspectSGR = regexp.MustCompile(`^\x1b\[[0-9]{0,6}(?:[;:][0-9]{0,6}){0,31}m`)

const (
	inspectMaxAxis    = 512
	inspectMaxCells   = 128 << 10
	inspectMaxCorners = 256
)

// ParseFrame is built for trusted, already laid-out tmux output. In particular
// it can expand cursor-forward CSI without limit and pads ragged input to a
// rectangle. Preflight the v1 (SGR-only) format before giving it untrusted data.
func parseInspectFrame(raw string, styled bool) (*driver.Frame, error) {
	if !utf8.ValidString(raw) {
		return nil, errors.New("invalid frame UTF-8")
	}
	lineWidth, maxWidth, height, corners := 0, 0, 0, 0
	lines := strings.SplitSeq(strings.TrimSuffix(raw, "\n"), "\n")
	for line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if len(line) > 16<<10 || height >= inspectMaxAxis {
			return nil, errors.New("frame row limit exceeded")
		}
		lineWidth = 0
		for len(line) > 0 {
			n := strings.IndexAny(line, "\x1b\t")
			if n < 0 {
				n = len(line)
			}
			text := line[:n]
			for _, r := range text {
				if unicode.IsControl(r) {
					return nil, errors.New("unsupported frame control character")
				}
				if r == '╭' || r == '┌' {
					corners++
				}
			}
			lineWidth += ansi.StringWidth(text)
			line = line[n:]
			if len(line) > 0 && line[0] == '\t' {
				lineWidth += 8 // upper bound independent of parser tab alignment
				line = line[1:]
			} else if len(line) > 0 {
				match := inspectSGR.FindStringIndex(line)
				if !styled || match == nil {
					return nil, errors.New("unsupported frame escape sequence (only SGR styles are allowed in ANSI frames)")
				}
				line = line[match[1]:]
			}
		}
		maxWidth = max(maxWidth, lineWidth)
		height++
		if maxWidth > inspectMaxAxis || maxWidth*height > inspectMaxCells || corners > inspectMaxCorners {
			return nil, errors.New("frame geometry or border complexity limit exceeded")
		}
	}
	f := driver.ParseFrame(raw)
	if f.Bounds().Empty() {
		return nil, fmt.Errorf("%w: frame has no display cells", errMissingObservation)
	}
	return f, nil
}
