package main

import (
	"bytes"
	"io"
	"os"
	"sync"
	"time"
)

// stamped is a log writer that starts every line with the local time, so that a log kept in a plain file (launchd's
// StandardErrorPath, a redirect) tells when each thing happened.
type stamped struct {
	mu  sync.Mutex
	w   io.Writer
	now func() time.Time
	mid bool // the last write ended inside a line
}

// stampLog returns w with the time before every line. Under systemd's journal, which keeps the time of every line
// itself (it sets JOURNAL_STREAM for the service), it returns w as it is.
func stampLog(w io.Writer) io.Writer {
	if os.Getenv("JOURNAL_STREAM") != "" {
		return w
	}
	return &stamped{w: w, now: time.Now}
}

// Write sends p on in one write, so that lines of concurrent writers do not mix.
func (s *stamped) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stamp := s.now().Format(time.RFC3339) + " "
	var out bytes.Buffer
	for rest := p; len(rest) > 0; {
		if !s.mid {
			out.WriteString(stamp)
		}
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			out.Write(rest)
			s.mid = true
			break
		}
		out.Write(rest[:i+1])
		rest, s.mid = rest[i+1:], false
	}
	if _, err := s.w.Write(out.Bytes()); err != nil {
		return 0, err
	}
	return len(p), nil
}
