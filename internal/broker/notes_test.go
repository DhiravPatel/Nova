package broker

import "testing"

func TestCTR16_NotesOfThePublisher(t *testing.T) {
	const source, url = "org.opencontainers.image.source", "org.opencontainers.image.url"
	for _, x := range []struct{ source, url, want string }{
		{"https://github.com/example/app.git", "", "https://github.com/example/app/releases"},
		{"https://github.com/example/app/tree/main/x?y=1", "", "https://github.com/example/app/releases"},
		{"", "https://app.example.com/news", "https://app.example.com/news"},
		{"javascript:alert(1)", "http://app.example.com", ""},
		{"https://me:secret@app.example.com", "", ""},
		{"", "", ""},
	} {
		if s := notesOf(map[string]string{source: x.source, url: x.url}); s != x.want {
			t.Errorf("%+v: %q", x, s)
		}
	}
}
