package media

import "testing"

func TestGetName(t *testing.T) {
	cases := []struct{ raw, mime, kind, caption, want string }{
		{"movie.mkv", "video/x-matroska", "video", "", "movie.mkv"},
		{"", "video/mp4", "video", "", "video_abcd1234.mp4"},
		{"video.mp4", "video/mp4", "video", "My.Cool.Movie.2024.1080p.mp4", "My.Cool.Movie.2024.1080p.mp4"},
		{"", "video/mp4", "video", "▶️ File Name : Show S01E01", "Show S01E01.mp4"},
		{"report.pdf", "application/pdf", "document", "random chatter", "report.pdf"},
		{"", "image/jpeg", "photo", "", "photo_abcd1234.jpg"},
	}
	for _, c := range cases {
		if got := GetName(c.raw, c.mime, c.kind, c.caption, "abcd1234"); got != c.want {
			t.Errorf("GetName(%q,%q,%q,%q)=%q want %q", c.raw, c.mime, c.kind, c.caption, got, c.want)
		}
	}
}

func TestHash(t *testing.T) {
	h := Hash("s", 42)
	if len(h) != HashLen || !ValidHash("s", 42, h) || ValidHash("s", 43, h) || ValidHash("x", 42, h) {
		t.Fatal("hash validation broken")
	}
}

func TestSplitExt(t *testing.T) {
	if splitExt(".bashrc")[1] != "" || splitExt("a.b.c")[1] != ".c" || splitExt("noext")[1] != "" {
		t.Fatal("splitExt")
	}
}
