package env

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseAccountInputLines_UserFormat(t *testing.T) {
	raw := `
demo_user01@example.com----http://mail.example.com/api/controller.php?username=demo_user01@example.com&password=mock_token_0001
demo_user02@example.com----http://mail.example.com/api/controller.php?username=demo_user02@example.com&password=mock_token_0002
demo_user03@example.com----http://mail.example.com/api/controller.php?username=demo_user03@example.com&password=mock_token_0003
`
	specs := ParseAccountInputLines(raw)
	if len(specs) != 3 {
		t.Fatalf("expected 3 specs, got %d", len(specs))
	}
	if specs[0].Email != "demo_user01@example.com" {
		t.Fatalf("unexpected email: %q", specs[0].Email)
	}
	if specs[0].MailAPIURL != "http://mail.example.com/api/controller.php?username=demo_user01@example.com&password=mock_token_0001" {
		t.Fatalf("unexpected mail url: %q", specs[0].MailAPIURL)
	}
}

func TestExtractMailSnapshotFromBody(t *testing.T) {
	sample := "mbox_id：5\n主题：Use code 557954 to log in\n发件人：notification@email.meta.com\n内容：<style>.x{color:#141823}</style><div>Login code</div><div>557954</div>Menlo Park, CA 94025"
	snap := ExtractMailSnapshotFromBody(sample)
	if snap.MboxID != "5" || snap.Code != "557954" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
}

func TestFetchMailSnapshotMockServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("mbox_id：12\n主题：Your verification code is 618492\n内容：<div>618492</div>"))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	snap, err := FetchMailSnapshot(ctx, srv.URL)
	if err != nil {
		t.Fatalf("fetch failed: %v", err)
	}
	if snap.MboxID != "12" || snap.Code != "618492" {
		t.Fatalf("expected mbox_id=12 and code=618492, got %+v", snap)
	}
}
