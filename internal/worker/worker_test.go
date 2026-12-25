package worker

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"

	"github.com/GouthamSER/FileToLink-GO/internal/media"
)

// fakeTG answers upload.getFile from an in-memory file.
type fakeTG struct{ file []byte }

func (f fakeTG) Invoke(_ context.Context, in bin.Encoder, out bin.Decoder) error {
	req := in.(*tg.UploadGetFileRequest)
	end := min(req.Offset+int64(req.Limit), int64(len(f.file)))
	var b bin.Buffer
	res := &tg.UploadFile{Type: &tg.StorageFilePartial{}, Bytes: f.file[req.Offset:end]}
	if err := res.Encode(&b); err != nil {
		return err
	}
	return out.Decode(&b)
}

// stuck is a paused download: the first Write never returns until released.
type stuck struct{ release chan struct{} }

func (s stuck) Write([]byte) (int, error) { <-s.release; return 0, io.ErrClosedPipe }

func setup(size int) (*Pool, *Worker, *media.FileInfo, []byte) {
	file := make([]byte, size)
	for i := range file {
		file[i] = byte(i * 7 / 3)
	}
	w := New(0, nil, Tuning{Concurrency: 6, Prefetch: 3, ClientFetchs: 16, DCConns: 3, BufferChunks: 8})
	w.API = tg.NewClient(fakeTG{file})
	p := NewPool()
	p.Add(w)
	return p, w, &media.FileInfo{MsgID: 1, Size: int64(size), Loc: &tg.InputDocumentFileLocation{}}, file
}

func TestPausedClientsDoNotStallOthers(t *testing.T) {
	p, w, fi, file := setup(30*ChunkSize + 123)
	release := make(chan struct{})
	defer close(release)
	for range 8 { // far more than the shared budget can hold
		go func() { _ = p.Stream(context.Background(), w, fi, 0, fi.Size-1, stuck{release}, nil, nil) }()
	}
	time.Sleep(300 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var got bytes.Buffer
	if err := p.Stream(ctx, w, fi, 0, fi.Size-1, &got, nil, nil); err != nil {
		t.Fatalf("stream stalled behind paused clients: %v (%d bytes)", err, got.Len())
	}
	if !bytes.Equal(got.Bytes(), file) {
		t.Fatal("data mismatch")
	}
}

func TestRanges(t *testing.T) {
	p, w, fi, file := setup(5*ChunkSize + 777)
	for _, r := range [][2]int64{{0, 0}, {1, ChunkSize}, {ChunkSize - 1, 3*ChunkSize + 5}, {fi.Size - 10, fi.Size - 1}, {0, fi.Size - 1}} {
		var got bytes.Buffer
		if err := p.Stream(context.Background(), w, fi, r[0], r[1], &got, nil, nil); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), file[r[0]:r[1]+1]) {
			t.Fatalf("range %v: wrong bytes (%d)", r, got.Len())
		}
	}
	if n := len(p.buf); n != 0 {
		t.Fatalf("leaked %d budget tokens", n)
	}
}
