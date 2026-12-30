package env

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
	if specs[0].Email != "demo_user01@example.com" || specs[0].Password != "" {
		t.Fatalf("unexpected spec[0]: %+v", specs[0])
	}
	if specs[0].MailAPIURL != "http://mail.example.com/api/controller.php?username=demo_user01@example.com&password=mock_token_0001" {
		t.Fatalf("unexpected mail url: %q", specs[0].MailAPIURL)
	}
}

func TestParseAccountInputLines_PasswordAndWebmailAutoDetect(t *testing.T) {
	raw := `
alpha01@example.com----Sample#908172aA!----https://mail-center.example.com/a/alpha01@example.com
alpha02@example.com----Sample#112233bB!
账号：alpha03@example.com----密码：Sample#445566cC!:----接码：https://mail-center.example.com/a/alpha03@example.com
https://mail-center.example.com/a/alpha04@example.com
`
	specs := ParseAccountInputLines(raw)
	if len(specs) != 4 {
		t.Fatalf("expected 4 specs, got %d", len(specs))
	}

	// 1. 邮箱----带#与!密码----新式 /a/ 接码网址
	if specs[0].Email != "alpha01@example.com" ||
		specs[0].Password != "Sample#908172aA!" ||
		specs[0].MailAPIURL != "https://mail-center.example.com/a/alpha01@example.com" {
		t.Fatalf("unexpected spec[0]: %+v", specs[0])
	}

	// 2. 邮箱----密码（无接码网址）
	if specs[1].Email != "alpha02@example.com" ||
		specs[1].Password != "Sample#112233bB!" ||
		specs[1].MailAPIURL != "" {
		t.Fatalf("unexpected spec[1]: %+v", specs[1])
	}

	// 3. 带中文前缀标签与末尾特殊字符的密码必须原样完整保留
	if specs[2].Email != "alpha03@example.com" ||
		specs[2].Password != "Sample#445566cC!:" ||
		specs[2].MailAPIURL != "https://mail-center.example.com/a/alpha03@example.com" {
		t.Fatalf("unexpected spec[2]: %+v", specs[2])
	}

	// 4. 仅粘贴 /a/<邮箱> 网址时自动从路径中提取邮箱
	if specs[3].Email != "alpha04@example.com" ||
		specs[3].Password != "" ||
		specs[3].MailAPIURL != "https://mail-center.example.com/a/alpha04@example.com" {
		t.Fatalf("unexpected spec[3]: %+v", specs[3])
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

func TestFetchMailSnapshot_NewCodeGatewayWebmailAndRetry(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/a/") {
			t.Fatalf("should call JSON API /api/v1/code/... instead of HTML shell /a/: got %s", r.URL.Path)
		}
		if !strings.HasPrefix(r.URL.Path, "/api/v1/code/") {
			http.NotFound(w, r)
			return
		}
		cur := atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		if cur == 1 {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status_code":502,"data":{"status":"error","account":"box01@example.com","message":"upstream timeout"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status_code":0,"data":{"status":"ok","account":"box01@example.com","code":"749205","sent_at":"2026-12-30T06:40:00.000Z","received_at":"2026-12-30T06:40:02.000Z"}}`))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	snap, err := FetchMailSnapshotForAccount(ctx, srv.URL+"/a/box01@example.com", "box01@example.com")
	if err != nil {
		t.Fatalf("gateway fetch failed: %v", err)
	}
	if snap.Code != "749205" || snap.MboxID == "" || atomic.LoadInt32(&hits) < 2 {
		t.Fatalf("expected retry to recover code 749205, got snap=%+v hits=%d", snap, atomic.LoadInt32(&hits))
	}
}

func TestFetchInboxKittenSnapshot_SubjectAndHTMLFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/mail/list":
			rec := r.URL.Query().Get("recipient")
			if rec == "subjuser" {
				_, _ = w.Write([]byte(`[
					{"id":"msg_old","timestamp":1798500000.1,"storage":{"region":"us-east4","key":"k_old"},"message":{"headers":{"subject":"為你的帳號設定密碼"}}},
					{"id":"msg_new","timestamp":1798600000.9,"storage":{"region":"us-west1","key":"k_new"},"message":{"headers":{"subject":"使用代碼「 836419 」登入"}}}
				]`))
				return
			}
			if rec == "htmluser" {
				_, _ = w.Write([]byte(`[
					{"id":"msg_html","timestamp":1798600100.5,"storage":{"region":"us-east4","key":"k_html"},"message":{"headers":{"subject":"Verify your login"}}}
				]`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		case "/api/v1/mail/getHtml":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><style>.c{color:#123456}</style><body><a href="https://example.com/track/998877">link</a><div>Your security code</div><div>492017</div></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	// 1) 主题直接含繁体「使用代碼「 836419 」登入」，单次列表请求即精准提取最新一封
	s1, err := fetchInboxKittenSnapshot(ctx, srv.URL, "subjuser")
	if err != nil || s1.MboxID != "msg_new" || s1.Code != "836419" {
		t.Fatalf("subject extraction failed: snap=%+v err=%v", s1, err)
	}

	// 2) 主题无数字时自动回退 getHtml，且免疫 CSS #123456 与 <a href=".../998877"> 干扰，精准提取 492017
	s2, err := fetchInboxKittenSnapshot(ctx, srv.URL, "htmluser")
	if err != nil || s2.MboxID != "msg_html" || s2.Code != "492017" {
		t.Fatalf("html fallback extraction failed: snap=%+v err=%v", s2, err)
	}
}
