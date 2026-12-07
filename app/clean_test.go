package app

import (
	"strings"
	"testing"
	"unicode"

	glider "github.com/gliderlabs/ssh"
	"golang.org/x/crypto/ssh"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
	"github.com/anasaljboor/tazsh/internal/sshx/sshxtest"
)

func TestCleanRemote(t *testing.T) {
	for _, tt := range []struct {
		in, want  string
		multiline bool
	}{
		{"Verification code: ", "Verification code: ", false},
		{"Welcome to db-1\nAuthorised use only.", "Welcome to db-1\nAuthorised use only.", true},
		{"Welcome\r\nback", "Welcome back", false},
		{"Welcome\r\nback", "Welcome\nback", true},
		{"a\tb", "a b", false},
		{"bücher ✓", "bücher ✓", false},
		{"\x1b[2Jclear", "clear", false},
		{"\x1b[1;31mred\x1b[0m", "red", false},
		{"\x1b]0;evil title\x07ok", "ok", false},
		{"\x1b]0;evil title\x1b\\ok", "ok", false},
		{"\x1b]52;c;ZXZpbA==\x07copy", "copy", false},
		{"\x1bPq#0;2;0;0;0\x1b\\dcs", "dcs", false},
		{"\x1b]52;c;unterminated", "", false},
		{"ding\a", "ding", false},
		{"\u009b2Jc1", "c1", false},
		{"\u009d0;t\u009cc1", "c1", false},
		{"\x1b7saved", "saved", false},
		{"trail\x1b", "trail", false},
		{"bad\xffutf8", "bad�utf8", false},
		{"abc\u202edef", "abcdef", false},
		{"nul\x00del\x7f", "nuldel", false},
		{"one\u2028two\u2029three", "one two three", false}, // line and paragraph separators break lines in a GUI
		{"one\u2028two\u2029three", "one\ntwo\nthree", true},
	} {
		if got := cleanRemote(tt.in, tt.multiline, maxMultiLine); got != tt.want {
			t.Errorf("cleanRemote(%q, %v) = %q, want %q", tt.in, tt.multiline, got, tt.want)
		}
	}
}

func TestCleanRemoteCaps(t *testing.T) {
	for _, limit := range []int{maxSignal, maxLine, maxMultiLine} {
		got := cleanRemote(strings.Repeat("é", limit), true, limit)
		if len(got) > limit || !strings.HasSuffix(got, "…") || !strings.HasPrefix(got, "éé") {
			t.Errorf("limit %d: %d bytes, %q…", limit, len(got), got[:8])
		}
		if s := strings.Repeat("a", limit); cleanRemote(s, false, limit) != s {
			t.Errorf("limit %d: text that fits was cut", limit)
		}
	}
}

// hostile is server text carrying a screen clear, a title set, a clipboard write and a bell.
const hostile = "\x1b[2J\x1b]0;owned\x07\x1b]52;c;ZXZpbA==\x07\a"

// noEscapes fails when s holds a control character other than a newline. Escapes shown as
// visible text ("\x1b" from sshx, quoted by x/crypto) are inert and may remain.
func noEscapes(t *testing.T, what, s string) {
	t.Helper()
	if strings.ContainsFunc(s, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }) {
		t.Errorf("%s carries the server's escapes: %q", what, s)
	}
}

func TestRemoteTextSanitised(t *testing.T) {
	t.Run("signal", func(t *testing.T) {
		st := serve(t, sshxtest.Options{Shell: func(s glider.Session) {
			_, _ = s.SendRequest("exit-signal", false, ssh.Marshal(struct {
				Signal     string
				CoreDumped bool
				Error      string
				Lang       string
			}{Signal: "KILL" + hostile + strings.Repeat("X", 100), Error: hostile}))
			_ = s.Close()
		}}, true)
		if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1"}); err != nil {
			t.Fatal(err)
		}
		e, _ := st.until(t, isClosed)
		c := e.GetSessionClosed()
		if c.GetReason() != pb.CloseReason_CLOSE_REASON_SIGNALED || !strings.HasPrefix(c.GetSignal(), "KILL") ||
			len(c.GetSignal()) > maxSignal || !strings.HasSuffix(c.GetSignal(), "…") {
			t.Errorf("closed: %v", c)
		}
		noEscapes(t, "signal", c.GetSignal())
		noEscapes(t, "error", c.GetError().GetMessage())
	})
	t.Run("keyboard-interactive", func(t *testing.T) {
		st := serve(t, sshxtest.Options{Keys: []ssh.PublicKey{sshxtest.NewSigner(t).PublicKey()}, Keyboard: "123456",
			Instruction: "Read this" + hostile + "\nline two", Question: "Code" + hostile + ": "}, true)
		var asked, notices []string
		st.a.Subscribe(func(e *pb.Event) {
			if n := e.GetNotice(); n != nil {
				notices = append(notices, n.GetMessage())
			}
			if q := e.GetPromptAsk(); q != nil {
				asked = append(asked, q.GetMessage())
				if err := st.a.Respond(q.GetPromptId(), &pb.PromptAnswer{Answer: []byte("123456")}); err != nil {
					t.Error(err)
				}
			}
		})
		if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1", Command: "true", Interactive: true}); err != nil {
			t.Fatal(err)
		}
		st.until(t, isClosed)
		if len(asked) != 1 || len(notices) != 1 || !strings.Contains(notices[0], "Read this") || !strings.Contains(notices[0], "\n(deploy@db-1) line two") {
			t.Fatalf("asked %q, notices %q", asked, notices)
		}
		noEscapes(t, "question", asked[0])
		noEscapes(t, "notice", notices[0])
	})
	t.Run("error", func(t *testing.T) {
		st := serve(t, sshxtest.Options{Channels: map[string]glider.ChannelHandler{
			"session": func(_ *glider.Server, _ *ssh.ServerConn, ch ssh.NewChannel, _ glider.Context) {
				_ = ch.Reject(ssh.Prohibited, "go away"+hostile)
			},
		}}, true)
		if _, err := st.open(t, &pb.SessionOpenRequest{HostRef: "db-1"}); err != nil {
			t.Fatal(err)
		}
		e, _ := st.until(t, isClosed)
		msg := e.GetSessionClosed().GetError().GetMessage()
		if e.GetSessionClosed().GetReason() != pb.CloseReason_CLOSE_REASON_FAILED || !strings.Contains(msg, "go away") {
			t.Errorf("closed: %v", e)
		}
		noEscapes(t, "error", msg)
	})
}
