package sse

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func benchLines(n, width int) string {
	return strings.TrimSuffix(strings.Repeat(strings.Repeat("x", width)+"\n", n), "\n")
}

// BenchmarkReadMessage parses a stream of identical frames with ReadMessage.
func BenchmarkReadMessage(b *testing.B) {
	for _, bc := range []struct {
		name string
		data string
	}{
		{"Small", "hello"},
		{"Multiline10x20", benchLines(10, 20)},
		{"Multiline1000x80", benchLines(1000, 80)},
		{"SingleLine64KB", strings.Repeat("x", 64<<10)},
	} {
		b.Run(bc.name, func(b *testing.B) {
			frame, err := AppendMessage(nil, []byte("42"), "tick", []byte(bc.data))
			if err != nil {
				b.Fatal(err)
			}
			src := bytes.NewReader(frame)
			br := bufio.NewReaderSize(src, 4096)
			b.ReportAllocs()
			b.SetBytes(int64(len(frame)))
			for b.Loop() {
				src.Reset(frame)
				br.Reset(src)
				msg, err := ReadMessage(br)
				if err != nil {
					b.Fatal(err)
				}
				benchReadSink = msg
			}
		})
	}
}

// BenchmarkWriteMessageFreshBuffer is WriteMessage with a scratch buffer that
// has no capacity yet.
func BenchmarkWriteMessageFreshBuffer(b *testing.B) {
	for _, size := range []int{16, 8 << 10, 256 << 10} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			msg := &Message{Id: "42", Event: "tick", Data: strings.Repeat("x", size)}
			b.ReportAllocs()
			b.SetBytes(int64(size))
			for b.Loop() {
				var scratch bytes.Buffer
				if err := WriteMessage(io.Discard, msg, &scratch); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkPushSizes pushes to a discarding writer, isolating frame encoding.
func BenchmarkPushSizes(b *testing.B) {
	for _, bc := range []struct {
		name string
		data string
	}{
		{"1KB", strings.Repeat("x", 1<<10)},
		{"32KB", strings.Repeat("x", 32<<10)},
		{"256KB", strings.Repeat("x", 256<<10)},
		{"256KBMultiline", benchLines(256<<10/80, 79)},
	} {
		b.Run(bc.name, func(b *testing.B) {
			p, err := CreateHttpPusher(&discardResponseWriter{})
			if err != nil {
				b.Fatal(err)
			}
			defer p.Close()
			id, data := []byte("42"), []byte(bc.data)
			b.ReportAllocs()
			b.SetBytes(int64(len(data)))
			for b.Loop() {
				if err := p.PushBytes(id, "tick", data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkPushOverHTTP pushes through a real connection to a client that
// discards the stream.
func BenchmarkPushOverHTTP(b *testing.B) {
	for _, size := range []int{1 << 10, 32 << 10, 256 << 10} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			data := []byte(strings.Repeat("x", size))
			done := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				defer close(done)
				p, err := CreateHttpPusher(w)
				if err != nil {
					b.Error(err)
					return
				}
				defer p.Close()
				b.ReportAllocs()
				b.SetBytes(int64(size))
				for b.Loop() {
					if err := p.PushBytes([]byte("42"), "tick", data); err != nil {
						b.Error(err)
						return
					}
				}
			}))
			defer server.Close()

			resp, err := server.Client().Get(server.URL)
			if err != nil {
				b.Fatal(err)
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body)
			<-done
		})
	}
}
