package render

import (
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

type Out struct {
	b    strings.Builder
	Max  int
	Hint string
	Tail string // printed after any cut, so it is never lost to one
}

func (o *Out) P(format string, a ...any) {
	fmt.Fprintf(&o.b, format, a...)
	if !strings.HasSuffix(format, "\n") {
		o.b.WriteByte('\n')
	}
}

func (o *Out) Raw(s string) { o.b.WriteString(s) }

func (o *Out) Len() int { return o.b.Len() }

func (o *Out) String() string { return o.b.String() }

func (o *Out) Table(head []string, rows [][]string) {
	o.Raw(Table(head, rows))
}

func Table(head []string, rows [][]string) string {
	n := len(head)
	for _, r := range rows {
		if len(r) > n {
			n = len(r)
		}
	}
	w := make([]int, n)
	all := rows
	if head != nil {
		all = append([][]string{head}, rows...)
	}
	for _, r := range all {
		for i, c := range r {
			if l := utf8.RuneCountInString(c); l > w[i] {
				w[i] = l
			}
		}
	}
	var b strings.Builder
	for _, r := range all {
		for i, c := range r {
			if i == len(r)-1 {
				b.WriteString(c)
				break
			}
			b.WriteString(c)
			b.WriteString(strings.Repeat(" ", w[i]-utf8.RuneCountInString(c)+2))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Agents read the size line as the end of the answer and stop reaching for head or tail.
func (o *Out) Flush(w io.Writer) {
	s := o.b.String()
	max := o.Max
	if max <= 0 {
		max = 10000
	}
	if len(s) > max {
		cut := strings.LastIndexByte(s[:max], '\n')
		if cut < max/2 {
			cut = max
		}
		hint := o.Hint
		if hint == "" {
			hint = "narrow the call"
		}
		s = s[:cut] + fmt.Sprintf("\n... cut at %s of %s: %s\n", Size(cut), Size(len(s)), hint)
	}
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	if o.Tail != "" {
		s += o.Tail + "\n"
	}
	fmt.Fprintf(w, "%s(adbmap: %s, read it whole)\n", s, Size(len(s)))
}

func Size(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d chars", n)
	}
	return fmt.Sprintf("%.1fk chars", float64(n)/1000)
}

func Bytes(n int64) string {
	switch {
	case n < 0:
		return "-" + Bytes(-n)
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	case n < 1<<30:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
}

func Dur(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func Ago(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return Dur(time.Since(t)) + " ago"
}

func Clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-3]) + "..."
}
