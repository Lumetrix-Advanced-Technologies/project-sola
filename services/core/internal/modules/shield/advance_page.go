package shield

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"html/template"
	"net/http"
	"strings"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The shopper page of shield's own advance link (sa1.… tokens; BUG-1136). The link a shopper gets is checkout's
// advance-fee page whenever checkout can issue one (issueLink); when it cannot (checkout not installed, killed, or a
// transient failure at the request), the message carried shield's own URL, which answered JSON only: a person could
// not pay from it. A browser (Accept: text/html) now gets a minimal page here: the seller, the order, the amount,
// the disclosures (Bangladesh: DCOG 2021, Bangla first) and one button per provider; the button calls POST …/pay as
// the checkout page does and follows the provider's hosted page (next_action / redirect_url), or the shop's payment
// page when the shop's policies must be agreed first (422 consent_required, payment_url) or the advance was replaced
// (409 advance_amount_changed, payment_url). payments' return page sends the payer back here (?payment=…). API
// clients (no text/html in Accept, every existing caller) keep the JSON view.

// wantsHTML reports whether the request comes from a browser (an API client never asks for text/html).
func wantsHTML(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

type advancePageData struct {
	View    AdvanceView
	Amount  string
	PayPath string // POST …/pay of this token
	Payment string // the return redirect's ?payment= (paid | unallocated | failed | pending), "" on the first visit
	Problem string // an error instead of the view ("" for the page)
	Nonce   string
	// Notice is the shopper fraud-check notice (D-1686), Bangla first like the disclosures.
	Notice pageNotice
}

// pageNotice is the fraud-check notice of a server-rendered shopper page.
type pageNotice struct {
	Version, HeadingBN, HeadingEN, TextBN, TextEN, LinkBN, LinkEN, PrivacyURL string
}

func noticeFor(shop string) pageNotice {
	return pageNotice{Version: contracts.ShopperNoticeVersion, HeadingBN: noticeHeadingBN, HeadingEN: noticeHeadingEN,
		TextBN: noticeText("bn", shop), TextEN: noticeText("en", shop), LinkBN: noticeLinkBN, LinkEN: noticeLinkEN, PrivacyURL: NoticePrivacyURL}
}

var advancePageTpl = template.Must(template.New("advance").Parse(`<!doctype html>
<html lang="bn"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{if .View.Merchant}}{{.View.Merchant}}{{else}}Advance payment{{end}}</title>
<style>body{font-family:system-ui,sans-serif;background:#f6f7f7;color:#1f2a2c;margin:0;padding:16px;line-height:1.5}
main{max-width:480px;margin:6vh auto 0;background:#fff;border-radius:12px;padding:24px;box-shadow:0 1px 3px rgba(0,0,0,.12)}
h1{font-size:20px;margin:0 0 4px}.muted{color:#5b6668;font-size:14px}.amount{font-size:28px;font-weight:600;margin:12px 0}
button{display:block;width:100%;margin:8px 0;padding:12px;font-size:16px;border:0;border-radius:8px;background:#1f2a2c;color:#fff;cursor:pointer}
button[disabled]{opacity:.5;cursor:default}a.resume{display:block;margin:8px 0;padding:12px;text-align:center;border-radius:8px;background:#1f2a2c;color:#fff;text-decoration:none}
.note{font-size:13px;color:#5b6668}.status{padding:12px;border-radius:8px;background:#eef4ee;margin:12px 0}.error{background:#fbeeee}
ul{padding-left:18px;font-size:13px;color:#3c4648}li{margin:4px 0}footer{max-width:480px;margin:16px auto;font-size:12px;color:#5b6668}
footer h2{font-size:13px;margin:12px 0 4px;color:#3c4648}footer a{color:inherit}</style></head><body><main>
{{if .Problem}}<h1>Advance payment · অগ্রিম পরিশোধ</h1><p class="status error">{{.Problem}}</p>{{else}}
<h1>{{if .View.Merchant}}{{.View.Merchant}}{{else}}Advance payment{{end}}</h1>
{{if .View.OrderNumber}}<p class="muted">Order · অর্ডার {{.View.OrderNumber}}</p>{{end}}
<p class="amount">{{.Amount}}</p>
<p>অর্ডার নিশ্চিত করতে এই অগ্রিম পরিশোধ করুন; এটি ডেলিভারির সময় মোট বিল থেকে বাদ যাবে।<br><span class="muted">{{.View.Message}}</span></p>
{{if eq .View.Status "paid"}}<p class="status">পরিশোধ হয়েছে, ধন্যবাদ। · Paid, thank you. The shop will confirm your order.</p>
{{else if eq .View.Status "expired"}}<p class="status error">এই লিংকের মেয়াদ শেষ। · This payment link has expired. The shop will contact you about your order.</p>
{{else if eq .View.Status "closed"}}<p class="status error">এই অগ্রিম আর প্রয়োজন নেই। · This advance is no longer open.</p>
{{else}}{{if eq .Payment "failed"}}<p class="status error">পেমেন্ট হয়নি, আবার চেষ্টা করুন। · The payment did not go through; try again.</p>
{{else if eq .Payment "pending"}}<p class="status">পেমেন্ট যাচাই হচ্ছে। · Your payment is being checked; this page updates when it is confirmed.</p>
{{else if eq .Payment "unallocated"}}<p class="status">পেমেন্ট পাওয়া গেছে, দোকান যাচাই করছে। · Your payment was received and is being checked by the shop.</p>{{end}}
{{if .View.NextAction}}<a class="resume" href="{{.View.NextAction.URL}}">পেমেন্ট চালিয়ে যান · Continue your payment</a>{{end}}
<div id="pay" data-pay="{{.PayPath}}">
{{range .View.ProviderOptions}}<button type="button" data-provider="{{.Name}}">{{.LabelBN}} · {{.Label}}</button>{{if .NoteBN}}<p class="note">{{.NoteBN}} {{.Note}}</p>{{end}}{{end}}
{{if not .View.ProviderOptions}}<p class="status error">এই মুহূর্তে অনলাইনে পরিশোধ করা যাচ্ছে না। · No online payment is available right now; the shop will contact you.</p>{{end}}
</div><p id="err" class="status error" hidden></p>{{end}}
{{if .View.Disclosures}}<ul>{{range .View.Disclosures}}<li>{{.BN}}<br><span class="muted">{{.EN}}</span></li>{{end}}</ul>{{end}}
<script nonce="{{.Nonce}}">(function(){var box=document.getElementById('pay');if(!box)return;var err=document.getElementById('err');
var btns=box.querySelectorAll('button[data-provider]');function fail(m){err.textContent=m||'The payment could not be opened; try again.';err.hidden=false;
btns.forEach(function(b){b.disabled=false})}
btns.forEach(function(b){b.addEventListener('click',function(){btns.forEach(function(x){x.disabled=true});err.hidden=true;
fetch(box.getAttribute('data-pay'),{method:'POST',headers:{'Content-Type':'application/json','Accept':'application/json'},
body:JSON.stringify({provider:b.getAttribute('data-provider'),return_url:location.origin+location.pathname})})
.then(function(r){return r.json().then(function(j){return{ok:r.ok,j:j||{}}})})
.then(function(x){if(x.ok){var u=(x.j.next_action&&x.j.next_action.url)||x.j.redirect_url;if(u){location.href=u}else{fail()}}
else if(x.j.payment_url){location.href=x.j.payment_url}else{fail(x.j.detail||x.j.title)}}).catch(function(){fail()})})})})();</script>
{{end}}</main>
<footer id="privacy" data-notice-version="{{.Notice.Version}}"><h2 lang="bn">{{.Notice.HeadingBN}}</h2><p lang="bn">{{.Notice.TextBN}} <a href="{{.Notice.PrivacyURL}}">{{.Notice.LinkBN}}</a></p>
<h2>{{.Notice.HeadingEN}}</h2><p>{{.Notice.TextEN}} <a href="{{.Notice.PrivacyURL}}">{{.Notice.LinkEN}}</a></p></footer></body></html>`))

// renderAdvancePage writes the shopper page for view (or, with err, its refusal) with the headers of a payment page.
func (m *Module) renderAdvancePage(w http.ResponseWriter, r *http.Request, v AdvanceView, err error) error {
	nonce := make([]byte, 16)
	if _, rerr := rand.Read(nonce); rerr != nil {
		return rerr
	}
	d := advancePageData{View: v, Amount: taka(v.AmountMinor, v.Currency), Payment: r.URL.Query().Get("payment"),
		PayPath: strings.TrimSuffix(r.URL.Path, "/") + "/pay", Nonce: base64.StdEncoding.EncodeToString(nonce), Notice: noticeFor(v.Merchant)}
	status := http.StatusOK
	if err != nil {
		e := apperr.From(err)
		status, d.Problem = e.Status(), e.Message
		if status >= 500 {
			d.Problem = "The payment page is not available right now; try again in a moment."
		}
	}
	var buf bytes.Buffer
	if terr := advancePageTpl.Execute(&buf, d); terr != nil {
		return terr
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'nonce-"+d.Nonce+
		"'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_, werr := w.Write(buf.Bytes())
	return werr
}
