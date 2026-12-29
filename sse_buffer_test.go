package sse

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
)

// TestReadMessageDataLineOrder covers the lookahead that picks where the first
// data line is stored, for every kind of line that can follow it and for
// readers that buffer anything from one byte to the whole stream.
func TestReadMessageDataLineOrder(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("x", 100)
	cases := []struct {
		name, input string
		want        Message
	}{
		{"single", "data: a\n\n", Message{Data: "a"}},
		{"single crlf", "data: a\r\n\r\n", Message{Data: "a"}},
		{"multi", "data: a\ndata: b\ndata: c\n\n", Message{Data: "a\nb\nc"}},
		{"empty lines", "data:\ndata:\n\n", Message{Data: "\n"}},
		{"id after data", "data: a\nid: 1\n\n", Message{Id: "1", Data: "a"}},
		{"id between data", "data: a\nid: 1\ndata: b\n\n", Message{Id: "1", Data: "a\nb"}},
		{"unknown d field", "data: a\ndx: 1\n\n", Message{Data: "a"}},
		{"comment after data", "data: a\n: b\n\n", Message{Data: "a\nb"}},
		{"eof after data", "data: a", Message{Data: "a"}},
		{"long lines", "data: " + long + "\ndata: " + long + "\n\n", Message{Data: long + "\n" + long}},
	}
	for _, tc := range cases {
		for _, chunk := range []int{1, 3, 8, 1 << 10} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, chunk), func(t *testing.T) {
				src := &chunkReader{r: strings.NewReader(tc.input), n: chunk}
				got, err := ReadMessage(bufio.NewReaderSize(src, 16))
				if err != nil {
					t.Fatal(err)
				}
				if *got != tc.want {
					t.Fatalf("ReadMessage() = %#v, want %#v", *got, tc.want)
				}
			})
		}
	}
}

type chunkReader struct {
	r io.Reader
	n int
}

func (c *chunkReader) Read(p []byte) (int, error) { return c.r.Read(p[:min(len(p), c.n)]) }

// TestPooledBuffersAreNotShared reads and pushes large messages concurrently
// and checks that no message sees another one's bytes.
func TestPooledBuffersAreNotShared(t *testing.T) {
	t.Parallel()

	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			line := strings.Repeat(string(rune('a'+g)), 40<<10)
			want := Message{Id: fmt.Sprint(g), Event: "e" + fmt.Sprint(g), Data: line + "\n" + line}
			var kept []*Message
			for range 20 {
				w := &recordingResponseWriter{}
				p, err := CreateHttpPusher(w)
				if err != nil {
					t.Error(err)
					return
				}
				if err := p.Push(&want); err != nil {
					t.Error(err)
					return
				}
				frame, _ := w.snapshot()
				msg, err := ReadMessage(strings.NewReader(frame))
				if err != nil {
					t.Error(err)
					return
				}
				kept = append(kept, msg)
			}
			for _, msg := range kept {
				if *msg != want {
					t.Errorf("goroutine %d: message corrupted", g)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestLargePushRejectsLineBreaks(t *testing.T) {
	t.Parallel()

	w := &recordingResponseWriter{}
	p, err := CreateHttpPusher(w)
	if err != nil {
		t.Fatal(err)
	}
	data := strings.Repeat("x", 256<<10)
	if err := p.Push(&Message{Id: "a\nb", Data: data}); !errors.Is(err, ErrInvalidField) {
		t.Fatalf("Push() error = %v, want ErrInvalidField", err)
	}
	if got, _ := w.snapshot(); got != "" {
		t.Fatalf("rejected push wrote %d bytes", len(got))
	}
}

// TestWriteMessageKeepsBufferContents pins that WriteMessage appends to buf
// and writes all of it, whether or not buf has to grow.
func TestWriteMessageKeepsBufferContents(t *testing.T) {
	t.Parallel()

	for _, size := range []int{1, 100 << 10} {
		var buf, out bytes.Buffer
		buf.WriteString(": first\n\n")
		data := strings.Repeat("x", size)
		if err := WriteMessage(&out, &Message{Id: "1", Data: data + "\n" + data}, &buf); err != nil {
			t.Fatal(err)
		}
		want := ": first\n\nid: 1\ndata: " + data + "\ndata: " + data + "\n\n"
		if out.String() != want || buf.String() != want {
			t.Fatalf("size %d: unexpected output", size)
		}
	}
}
