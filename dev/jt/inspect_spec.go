package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

var errRecordedSpec = errors.New("unsupported or malformed v1 terminal assertion summary")

// v1 stores a human-readable CheckSpec.Summary, not a wire representation.
// Accept only recognized forms that round-trip through the live engine and
// never guess predicates from generic E2E assertion prose.
func recordedCheck(ev driver.RecordedEvent) (driver.CheckSpec, error) {
	if ev.Name != "assert" || ev.Target == "" || ev.Expected == "" {
		return driver.CheckSpec{}, fmt.Errorf("%w: event has no recorded terminal predicate", errMissingObservation)
	}
	if len(ev.Expected) > 4096 || len(ev.Target) > 512 {
		return driver.CheckSpec{}, errRecordedSpec
	}
	for _, marker := range []string{"[REDACTED", "<HOME>", "<USER_HOME>", "<REPO>", "<STATE>"} {
		if strings.Contains(ev.Expected, marker) || strings.Contains(ev.Target, marker) {
			return driver.CheckSpec{}, fmt.Errorf("%w: assertion predicate was sanitized", errMissingObservation)
		}
	}
	region, err := recordedRegion(ev.Target)
	if err != nil {
		return driver.CheckSpec{}, err
	}
	spec := driver.CheckSpec{Region: region}
	if ev.Expected == ev.Target+" gone" {
		spec.RegionGone = true
	} else {
		body, ok := strings.CutPrefix(ev.Expected, ev.Target+" [")
		body, closed := strings.CutSuffix(body, "]")
		if !ok || !closed || body == "" {
			return driver.CheckSpec{}, errRecordedSpec
		}
		for {
			clause, rest := recordedClause(body)
			if clause == nil || len(spec.Clauses) >= 32 {
				return driver.CheckSpec{}, errRecordedSpec
			}
			spec.Clauses = append(spec.Clauses, clause)
			if rest == "" {
				break
			}
			body, ok = strings.CutPrefix(rest, ", ")
			if !ok {
				return driver.CheckSpec{}, errRecordedSpec
			}
		}
	}
	if spec.Validate() != nil || spec.Summary() != ev.Expected {
		return driver.CheckSpec{}, errRecordedSpec
	}
	return spec, nil
}

func recordedRegion(raw string) (driver.RegionSpec, error) {
	switch raw {
	case "screen":
		return driver.ScreenRegion(), nil
	case "footer":
		return driver.FooterRegion(), nil
	}
	kind, arg, ok := strings.Cut(raw, "(")
	arg, closed := strings.CutSuffix(arg, ")")
	if !ok || !closed {
		return driver.RegionSpec{}, errRecordedSpec
	}
	switch kind {
	case "rect":
		var r driver.Rect
		if _, err := fmt.Sscanf(arg, "(x=%d,y=%d,w=%d,h=%d)", &r.X, &r.Y, &r.W, &r.H); err == nil &&
			r.X >= 0 && r.Y >= 0 && r.W > 0 && r.H > 0 && max(r.X, r.Y, r.W, r.H) <= inspectMaxAxis {
			return driver.RectRegion(r), nil
		}
	case "dialog", "pane":
		region := driver.DialogRegion("")
		if kind == "pane" {
			region = driver.PaneRegion("")
		}
		switch {
		case arg == "*":
			return region, nil
		case strings.HasPrefix(arg, "/") && strings.HasSuffix(arg, "/") && len(arg) >= 2:
			region.TitlePattern = recordedRegex(arg[1 : len(arg)-1])
			if region.TitlePattern != nil {
				return region, nil
			}
		default:
			if text, tail, ok := recordedLiteral(arg); ok && tail == "" {
				region.Title = text
				return region, nil
			}
		}
	}
	return driver.RegionSpec{}, errRecordedSpec
}

func recordedClause(src string) (driver.Clause, string) {
	for _, c := range []driver.Clause{driver.NoSelection(), driver.NoClipping()} {
		if tail, ok := strings.CutPrefix(src, c.Description()); ok {
			return c, tail
		}
	}
	key, arg, ok := strings.Cut(src, "(")
	if !ok {
		return nil, ""
	}
	if strings.HasPrefix(arg, "/") {
		pattern, tail, ok := strings.Cut(arg[1:], "/)")
		if !ok {
			return nil, ""
		}
		re := recordedRegex(pattern)
		if re == nil {
			return nil, ""
		}
		switch key {
		case "present":
			return driver.PresentRegex(re), tail
		case "absent":
			return driver.AbsentRegex(re), tail
		case "selected":
			return driver.SelectedRegex(re), tail
		case "border-note":
			return driver.BorderNoteRegex(re), tail
		}
		return nil, ""
	}
	text, tail, ok := recordedLiteral(arg)
	if !ok {
		return nil, ""
	}
	var c driver.Clause
	switch key {
	case "present":
		c = driver.Present(text)
	case "absent":
		c = driver.Absent(text)
	case "selected":
		c = driver.Selected(text)
	case "not-clipped":
		c = driver.NotClipped(text)
	case "columns-aligned":
		texts := []string{text}
		for strings.HasPrefix(tail, ", ") {
			text, tail, ok = recordedLiteral(tail[2:])
			if !ok {
				return nil, ""
			}
			texts = append(texts, text)
		}
		c = driver.ColumnsAligned(texts...)
	case "aligned":
		attrs, rest, ok := strings.Cut(tail, ")")
		if ok {
			return recordedAlign(text, attrs), rest
		}
	case "style":
		// The style description can itself contain parentheses (e.g. idx(4)).
		// Spaces delimit attributes, so stop at the first un-nested ')'.
		return recordedStyle(text, tail)
	}
	if rest, ok := strings.CutPrefix(tail, ")"); ok {
		return c, rest
	}
	return nil, ""
}

func recordedLiteral(raw string) (text, rest string, ok bool) {
	if !strings.HasPrefix(raw, `"`) {
		return "", "", false
	}
	quoted, err := strconv.QuotedPrefix(raw)
	if err != nil {
		return "", "", false
	}
	text, err = strconv.Unquote(quoted)
	return text, raw[len(quoted):], err == nil
}

func recordedRegex(pattern string) *regexp.Regexp {
	// \Q without \E is legal in RE2 and could swallow the summary delimiter.
	if len(pattern) > 512 || strings.Contains(pattern, `\Q`) || strings.Contains(pattern, `/)`) {
		return nil
	}
	re, _ := regexp.Compile(pattern)
	return re
}

func recordedAlign(text, attrs string) driver.Clause {
	mode, value, ok := strings.Cut(strings.TrimPrefix(attrs, " "), "=")
	n, err := strconv.Atoi(value)
	if !ok || err != nil {
		return nil
	}
	switch mode {
	case "at col":
		return driver.AtColumn(text, n)
	case "left tol":
		return driver.Aligned(text, driver.AlignLeft, n)
	case "right tol":
		return driver.Aligned(text, driver.AlignRight, n)
	case "center tol":
		return driver.Aligned(text, driver.AlignCenter, n)
	}
	return nil
}

var recordedEmphasis = map[string]driver.Emphasis{
	"bold": driver.EmphasisBold, "faint": driver.EmphasisFaint, "italic": driver.EmphasisItalic,
	"underline": driver.EmphasisUnderline, "blink": driver.EmphasisBlink,
	"reverse": driver.EmphasisReverse, "strikethrough": driver.EmphasisStrikethrough,
}

func recordedStyle(text, tail string) (driver.Clause, string) {
	attrs, ok := strings.CutPrefix(tail, ": ")
	if !ok {
		return nil, ""
	}
	depth := 0
	for i, r := range attrs {
		switch r {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return recordedStyleAttrs(text, attrs[:i]), attrs[i+1:]
			}
			depth--
		}
	}
	return nil, ""
}

func recordedStyleAttrs(text, attrs string) driver.Clause {
	var m driver.StyleMatcher
	for part := range strings.SplitSeq(attrs, " ") {
		switch part {
		case "any":
		case "fg=nondefault":
			m.RequireFG = true
		case "bg=nondefault":
			m.RequireBG = true
		default:
			if key, val, ok := strings.Cut(part, "="); ok {
				c, err := driver.ParseColor(val)
				if err != nil {
					return nil
				}
				switch key {
				case "fg":
					m.FG = &c
				case "bg":
					m.BG = &c
				default:
					return nil
				}
				continue
			}
			flags, negated := strings.CutPrefix(part, "not(")
			if negated {
				flags = strings.TrimSuffix(flags, ")")
			}
			for flag := range strings.SplitSeq(flags, "+") {
				bit, ok := recordedEmphasis[flag]
				if !ok {
					return nil
				}
				if negated {
					m.AbsentEmphasis |= bit
				} else {
					m.Emphasis |= bit
				}
			}
		}
	}
	return driver.HasStyle(text, m)
}
