package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"github.com/google/uuid"
)

// µû░σìÅΦ«« processSession∩╝êGoogle WebChannel∩╝ë∩╝îσ╝Çσà│ web_channelπÇé
//
// σÉÄτ½»µ▓íµìó∩╝îµìóτÜäµÿ»Σ╝áΦ╛ôσ▒é∩╝ÜΣ╕èΦíîσÅæτÜäΦ┐ÿµÿ» StreamGenerate ΘéúΣ╕¬ inner µò░τ╗ä∩╝îΣ╕ïΦíîσ╕ºΘçîΦúàτÜä
// Φ┐ÿµÿ»ΦÇüσôìσ║öΘéúσÑùµò░τ╗ä∩╝ê[null,[cid,rid],null,null,[[rc,[µ¡úµûç]ΓÇª]]ΓÇª]∩╝ëπÇéµëÇΣ╗ÑΦ┐ÖΘçîµèèΣ╕ïΦíîσ╕º
// σîàµêÉΦÇüµá╝σ╝ÅτÜä wrb.fr ΦíîΣ║ñτ╗ÖΦ░âτö¿µû╣∩╝îµ¡úµûçπÇüµÇ¥ΦÇâΘô╛πÇüµ¿íσ₧ïσÉìπÇüΘÖìτ║ºσêñµû¡πÇüσ¬ÆΣ╜ôσÅûσ¢₧Θâ╜σÄƒµá╖σñìτö¿πÇé
//
// µ╡üτ¿ï∩╝êhost µÿ» geminiweb-pa.clients6.google.com∩╝ë∩╝Ü
//  1. µÅíµëï POST count=0∩╝Üµï┐ gsessionid∩╝êσôìσ║öσñ┤∩╝ëσÆî SID∩╝êσôìσ║öΣ╜ô∩╝ëπÇéΘë┤µ¥âσ£¿Φ┐ÖΣ╕Çµ¡Ñτ╗æσê░Σ╝ÜΦ»¥Σ╕è∩╝Ü
//     $httpHeaders ΘçîτÜä API keyπÇüµ¿íσ₧ïσñ┤πÇüSAPISIDHASH∩╝îσèáΣ╕èΦ┐Öµ¥íΦ»╖µ▒éµ£¼Φ║½σ╕ªτÜä cookieπÇé
//  2. Σ╕ïΦíî GET Θò┐Φ╜«Φ»ó∩╝Üσ╕ºµÿ»πÇîΘò┐σ║ª\n JSONπÇìΘªûσ░╛τ¢╕µÄÑπÇéµ£ìσèíτ½»τ║ª 60 τºÆτ⌐║Θù▓σ░▒σà│∩╝îΦªüσ╕ª AID ΘçìΦ┐₧πÇé
//  3. Σ╕èΦíî POST∩╝Üofs=0 σÅæ inner∩╝êµ¡úµûçµº╜τòÖτ⌐║∩╝ë∩╝¢Σ╕ïΦíîσ¢₧Σ║åτí«Φ«ñσÉÄΘÜö wcPromptGap σÅæ ofs=1 µ¡úµûç∩╝¢
//     τ£ïσê░πÇîτöƒµêÉσ«îµ»òπÇìµáçΦ«░σÉÄσÅæ ofs=2 µö╢σ░╛∩╝îµ£ìσèíτ½»σÅæσ«îσë⌐Σ╜Öσ╕º∩╝êµáçΘóÿτ¡ë∩╝ëσåìτ╗Öτ╗ôµ¥ƒσ╕º
//     [null,null,null,[]]πÇé
//
// σ«₧µ╡ïσêñµì«∩╝ê2026-11-02∩╝îτÖ╗σ╜òσÅ╖ΘÇÉΘí╣σ»╣τàº∩╝ë∩╝Ü
//   - ofs=2 τ┤ºΦ╖ƒµ¡úµûçσÅæ∩╝Üµ£ëΣ╝ÜΦ»¥ id σÆîµáçΘóÿπÇüµ▓íµ£ëµ¡úµûçΓÇöΓÇöσ«âµÿ»µö╢σ░╛Σ┐íσÅ╖∩╝îσ┐àΘí╗τ¡ëτöƒµêÉσ«îµ»òπÇé
//   - µÅíµëï $httpHeaders σ╕ª SAPISIDHASH ΦÇîµÅíµëïΦ»╖µ▒éΣ╕ìσ╕ª cookie∩╝Üstatus 16πÇîτ╝║σç¡Φ»üπÇìπÇé
//     µëÇΣ╗ÑµÄêµ¥âσñ┤σÅ¬σ£¿µ£ë cookie µù╢σèá∩╝îcookie µ»ÅΣ╕Çµ¡ÑΘâ╜σ╕ªπÇé
//   - Σ╕ìσú░µÿÄ X-WebChannel-Content-Type: application/json+protobuf∩╝Ü400πÇîRoot element must be
//     a messageπÇì∩╝îµ£ìσèíτ½»µîë proto3 JSON Φºúµ₧É∩╝îJSPB µò░τ╗äΦó½µïÆπÇé
//   - GET Σ╕ìσ╕ªσç¡Φ»üπÇüΣ╕ìσ╕ª SAPISIDHASH Θâ╜Σ╕ìσ╜▒σôìτ╗ôµ₧£πÇé
//   - ofs=0 Σ╣ïσÉÄτ½ïσì│σÅæµ¡úµûç∩╝ÜσñÜµò░σÅ¬σ¢₧Σ╝ÜΦ»¥ id σÆî ridπÇüΣ╕ìτöƒµêÉ∩╝îΦºü wcPromptGapπÇé
//
// Φªåτ¢ûΦîâσ¢┤∩╝ÜσìòΦ╜«Φ┐Öµ¥íΦ╖»∩╝êstreamGenerateOnce∩╝ë∩╝îσ«₧µ╡ïµûçµ£¼∩╝ê3.6 Flash / 3.1 Pro / Flash-Lite∩╝î
// µ╡üσ╝ÅσÆîΘ¥₧µ╡üσ╝Å∩╝ëπÇüτ£ïσ¢╛πÇüτöƒσ¢╛πÇüσî┐σÉìΘâ╜ΘÇÜπÇéσñÜΦ╜«τ╗¡µÄÑ∩╝êconversation.go∩╝ëΣ╗ìΦ╡░ΦÇüτ½»τé╣πÇé
// σ╖▓τƒÑΘÖÉσê╢∩╝Üµë⌐σ▒òµÇ¥ΦÇâµ▓íσêçµêÉσèƒΓÇöΓÇöµ¿íσ₧ïσñ┤σ¡ùµ«╡ 16 τàºσÅæ∩╝îσ¢₧µèÑΣ╗ìµÿ»πÇî3.1 ProπÇìΦÇîΣ╕ìµÿ»πÇî3.1 Pro HighπÇìπÇé
// Θƒ│Σ╣ÉπÇüΦºåΘóæµ▓íµ╡ïπÇé
var wcEndpoint = "https://geminiweb-pa.clients6.google.com/v1/processSession"

// wcAckWait µÿ»τ¡ë ofs=0 τí«Φ«ñτÜäΣ╕èΘÖÉ∩╝îσê░τé╣µ▓íτ¡ëσê░Σ╣ƒτàºσÅæµ¡úµûçπÇé
const wcAckWait = 3 * time.Second

// wcPromptGap µÿ»µö╢σê░ ofs=0 τí«Φ«ñΣ╣ïσÉÄπÇüσÅæµ¡úµûçΣ╣ïσëìσåìτ¡ëτÜäµù╢Θù┤πÇé
//
// τí«Φ«ñσÅ¬Φ»┤µÿÄµö╢σê░Σ║å∩╝îΣ╕ìΦ»┤µÿÄΣ╝ÜΦ»¥σçåσñçσÑ╜Σ║å∩╝Üτí«Φ«ñσÉÄτ½ïσì│σÅæµ¡úµûç∩╝îσÉîΣ╕ÇΣ╕¬σÅ╖Φ┐₧τ╗¡σ«₧µ╡ïτ║ª 6 µ¼íσÅ¬µêÉ 1 µ¼í∩╝î
// σà╢Σ╜ÖσÅ¬σ¢₧Σ╝ÜΦ»¥ id σÆî ridπÇüΣ╕ìτöƒµêÉ∩╝îµêûσ¢₧Σ╕ÇσÅÑΘÇÜτö¿σñ▒Φ┤Ñµûçµíê∩╝¢ΘÜö 500ms Φ┐₧τ╗¡ 5 µ¼íσà¿µêÉπÇéµ╡ÅΦºêσÖ¿σ£¿τö¿µê╖
// µëôσ¡ùµù╢σ░▒σàêσÅæ ofs=0∩╝îµ¡úµûçΘÇÜσ╕╕ΘÜöσçáτºÆµëìσê░∩╝îµëÇΣ╗ÑΦ┐ÖΣ╕¬Θù┤ΘÜöµ£¼µ¥Ñσ░▒σ£¿πÇé
const wcPromptGap = 500 * time.Millisecond

// wcRequest µÿ»Σ╕Çµ¼íµû░σìÅΦ««Φ»╖µ▒éΘ£ÇΦªüτÜäσà¿Θâ¿Φ╛ôσàÑπÇé
type wcRequest struct {
	Inner    []interface{} // ofs=0 σÅæτÜä inner∩╝îµ¡úµûçµº╜τòÖτ⌐║
	Prompt   string        // ofs=1 σÅæτÜäµ¡úµûç
	HexID    string
	Mode     int
	Think    int
	Cookie   string
	SAPISID  string
	AuthUser int
}

// wcStatusError µÿ»µ£ìσèíτ½»σ£¿Σ╕ïΦíîσ╕ºΘçîτ╗ÖτÜäΘöÖΦ»»∩╝ê{"__sm__":{"status":ΓÇª}}∩╝ëπÇé
type wcStatusError struct {
	Code int // google.rpc.Code∩╝ê16=UNAUTHENTICATED∩╝ëµêû HTTP τè╢µÇüτáü∩╝ê400∩╝ë
	Msg  string
}

func (e *wcStatusError) Error() string {
	return fmt.Sprintf("processSession status %d: %s", e.Code, e.Msg)
}

// httpStatus µèèΣ╕ïΦíîΘöÖΦ»»µÿáσ░äµêÉ HTTP τè╢µÇü∩╝îτ╗ÖΣ╕èσ▒éΘçìΦ»òσÆî cookie σüÑσ║╖σ║ªτö¿πÇé
// σÅ¬µ£ë 16∩╝êτ╝║σç¡Φ»ü/σç¡Φ»üµùáµòê∩╝ëτ«ù cookie τÜäΘöÖ∩╝¢7∩╝êµ▓íΦ«ñσç║ API key∩╝ëµÿ»µêæΣ╗¼τÜäΘù«Θóÿ∩╝îΣ╕ìΦâ╜Φ«░σê░σÅ╖σñ┤Σ╕èπÇé
func (e *wcStatusError) httpStatus() int {
	switch e.Code {
	case 16:
		return 401
	case 400:
		return 400
	}
	return 502
}

// --- API key ---

// Θí╡Θ¥ó WIZ ΘçîτÜä d2zJAeπÇéΦ╖ƒτÖ╗σ╜òµÇüµùáσà│∩╝êσî┐σÉìΘí╡σÆîτÖ╗σ╜òΘí╡µÿ»σÉîΣ╕ÇΣ╕¬∩╝ë∩╝îµîëσç║σÅúτ╝ôσ¡ÿΣ╕ìσ┐àΦªü∩╝îσà¿σ▒ÇΣ╕ÇΣ╗╜πÇé
var wcKeyRe = regexp.MustCompile(`"d2zJAe":"(AIza[0-9A-Za-z_-]{35})"`)

const wcKeyTTL = 6 * time.Hour

var (
	wcKeyMu sync.Mutex
	wcKey   string
	wcKeyAt time.Time
)

func webChannelAPIKey(ctx context.Context, proxyURL string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	wcKeyMu.Lock()
	if wcKey != "" && time.Since(wcKeyAt) < wcKeyTTL {
		k := wcKey
		wcKeyMu.Unlock()
		return k, nil
	}
	wcKeyMu.Unlock()

	if err := ctx.Err(); err != nil {
		return "", err
	}
	body, err := fetchAppPage(ctx, "", 0, proxyURL)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return "", cerr
		}
		wcKeyMu.Lock()
		stale := wcKey
		wcKeyMu.Unlock()
		if stale != "" {
			return stale, nil
		}
		return "", fmt.Errorf("σÅû processSession API key: %w", err)
	}
	m := wcKeyRe.FindSubmatch(body)
	if m == nil {
		if cerr := ctx.Err(); cerr != nil {
			return "", cerr
		}
		wcKeyMu.Lock()
		stale := wcKey
		wcKeyMu.Unlock()
		if stale != "" {
			return stale, nil
		}
		return "", errors.New("σÅû processSession API key: Θí╡Θ¥óΘçîµ▓íµ£ë d2zJAe")
	}
	if cerr := ctx.Err(); cerr != nil {
		return "", cerr
	}
	wcKeyMu.Lock()
	wcKey, wcKeyAt = string(m[1]), time.Now()
	k := wcKey
	wcKeyMu.Unlock()
	return k, nil
}

// --- Φ»╖µ▒éσñ┤ ---

// wcModelHeaderBin µÿ» x-goog-ext-525001261-jspb τÜä proto τëê∩╝ÜJSPB µò░τ╗äΣ╕ïµáç n Γåö proto σ¡ùµ«╡ n+1πÇé
// σ¡ùµ«╡ 1=1πÇü5=hexπÇü15=modeπÇü16=thinkπÇéΦ╖ƒΦÇüσìÅΦ««Σ╕Çµá╖∩╝îµ£ìσèíτ½»ΘÇëµ¿íσ₧ïΦ«ñΦ┐ÖΣ╕¬σñ┤Σ╕ìΦ«ñ payloadπÇé
func wcModelHeaderBin(hexID string, mode, think int) string {
	var b []byte
	b = append(b, 0x08, 0x01)
	if hexID != "" {
		b = append(b, 0x2a)
		b = appendVarint(b, uint64(len(hexID)))
		b = append(b, hexID...)
	}
	if mode > 0 {
		b = append(b, 0x78) // 15<<3|0
		b = appendVarint(b, uint64(mode))
	}
	if think > 0 {
		b = append(b, 0x80, 0x01) // 16<<3|0
		b = appendVarint(b, uint64(think))
	}
	return base64.StdEncoding.EncodeToString(b)
}

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

// wcHTTPHeaders µÿ»µÅíµëï URL Θçî $httpHeaders τÜäσÇ╝∩╝ê"K:V\r\n" µï╝µÄÑ∩╝ëπÇé
// µÄêµ¥âσñ┤σÅ¬σ£¿µ£ë cookie µù╢σèá∩╝Üσ╕ªµÄêµ¥âσñ┤Σ╕ìσ╕ª cookie µ£ìσèíτ½»σêñπÇîτ╝║σç¡Φ»üπÇì∩╝êΦºüµûçΣ╗╢σñ┤∩╝ëπÇé
// µû░σìÅΦ««τÜä host σ╕ªΣ╕ìΣ║å /u/N Φ╖»σ╛ä∩╝îΘÇëσÅ╖Θ¥á X-Goog-AuthUser∩╝êµ╡ÅΦºêσÖ¿µèôσîàσªéµ¡ñ∩╝ëπÇé
func wcHTTPHeaders(apiKey string, r wcRequest) string {
	var b strings.Builder
	add := func(k, v string) { b.WriteString(k + ":" + v + "\r\n") }
	add("X-Goog-Api-Key", apiKey)
	add("x-goog-ext-525001261-bin", wcModelHeaderBin(r.HexID, r.Mode, r.Think))
	add("X-WebChannel-Content-Type", "application/json+protobuf")
	if r.Cookie != "" && r.SAPISID != "" {
		add("Authorization", makeSAPISIDHash(r.SAPISID))
		add("X-Goog-AuthUser", strconv.Itoa(r.AuthUser))
	}
	return b.String()
}

func wcZX() string {
	const chars = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 12)
	for i := range b {
		b[i] = chars[rand.Intn(len(chars))]
	}
	return string(b)
}

// --- HTTP ---

type wcResp struct {
	status    int
	setCookie []string
	sessionID string
	body      io.ReadCloser
}

// wcSend σÅæΣ╕Çµ¥íΦ»╖µ▒éπÇéΦ╖ƒ doGeminiRequest σÉîΣ╕ÇσÑùσç║σÅúΦºäσêÖ∩╝ÜΘàìΣ║åΣ╗úτÉåΦ╡░ stdlib∩╝îτ¢┤Φ┐₧Φ╡░ tls-clientπÇé
var wcSend = func(ctx context.Context, method, u, body, cookie, proxyURL string) (*wcResp, error) {
	headers := map[string]string{
		"Accept":          "*/*",
		"Accept-Language": "en-US,en;q=0.9",
		"Origin":          "https://gemini.google.com",
		"Referer":         "https://gemini.google.com/",
	}
	if method == "POST" {
		headers["Content-Type"] = "application/x-www-form-urlencoded"
	}
	if cookie != "" {
		headers["Cookie"] = cookie
	}
	var rd io.Reader
	if method == "POST" {
		rd = strings.NewReader(body)
	}
	if proxyURL != "" {
		req, err := http.NewRequestWithContext(ctx, method, u, rd)
		if err != nil {
			return nil, err
		}
		applyChromeHeaders(req)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := getStdlibClient(proxyURL).Do(req)
		if err != nil {
			return nil, wcRedactErr(err)
		}
		return &wcResp{resp.StatusCode, resp.Header.Values("Set-Cookie"),
			resp.Header.Get("X-HTTP-Session-Id"), resp.Body}, nil
	}
	req, err := fhttp.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	applyBrowserFHeaders(req)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := getTLSClient().Do(req)
	if err != nil {
		return nil, wcRedactErr(err)
	}
	return &wcResp{resp.StatusCode, resp.Header.Values("Set-Cookie"),
		resp.Header.Get("X-HTTP-Session-Id"), resp.Body}, nil
}

// wcRedactErr σÄ╗µÄëΦ┐₧µÄÑσ▒éΘöÖΦ»»Θçî URL τÜäµƒÑΦ»óΣ╕▓πÇéstdlib σÆî fhttp τÜä Do σñ▒Φ┤Ñµù╢Φ┐öσ¢₧ *url.Error∩╝î
// Error() Σ╝Üσ╕ªσ«îµò┤ URL∩╝ÜµÅíµëï URL τÜä $httpHeaders Θçîµ£ë SAPISIDHASH σÆî API key∩╝îΣ╕èΣ╕ïΦíî URL Θçîµ£ë
// Σ╝ÜΦ»¥ id∩╝îσÄƒµá╖Σ╕èµè¢Σ╝ÜΦ┐¢µùÑσ┐ùπÇüΦ»╖µ▒éΦ«░σ╜òσÆîΦ┐öσ¢₧τ╗Öσ«óµê╖τ½»τÜäΘöÖΦ»»Σ┐íµü»πÇéΣ┐¥τòÖ Err∩╝îΦ╢àµù╢σêñµû¡Σ╕ìσÅùσ╜▒σôìπÇé
func wcRedactErr(err error) error {
	ue, ok := err.(*url.Error)
	if !ok {
		return err
	}
	cp := *ue
	if i := strings.IndexByte(cp.URL, '?'); i >= 0 {
		cp.URL = cp.URL[:i] + "?<redacted>"
	}
	return &cp
}

// --- σ╕º ---

// wcItem µÿ»Σ╕ïΦíîσ╕ºΘçîτÜäΣ╕ÇΘí╣ [id, payload]πÇé
type wcItem struct {
	ID      int64
	Payload json.RawMessage
}

// wcReadFrames Σ╗Ä r ΘçîΘÇÉσ╕ºΦ»╗σç║ [id,payload] Θí╣Σ║ñτ╗Ö fn∩╝îfn Φ┐öσ¢₧ false σ░▒σü£πÇé
//
// σ╕ºµá╝σ╝Åµÿ»πÇîΘò┐σ║ª\n JSONπÇìΘªûσ░╛τ¢╕µÄÑπÇüµ▓íµ£ëσêåΘÜöτ¼ªπÇéΘò┐σ║ªµîë JS σ¡ùτ¼ªΣ╕▓Θò┐σ║ªΦ«í∩╝êUTF-16 τáüσàâ∩╝ë∩╝î
// Φ╖ƒ Go τÜäσ¡ùΦèéµò░σ»╣Σ╕ìΣ╕è∩╝îµëÇΣ╗ÑΣ╕ìµîëΘò┐σ║ªσêç∩╝ÜΘò┐σ║ªσ╜ôΣ╕ÇΣ╕¬ JSON µò░σ¡ùΦ»╗µÄë∩╝îσÉÄΘ¥óτ┤ºΦ╖ƒτÜäσ░▒µÿ»Σ╕ÇΣ╕¬σ«îµò┤
// JSON σÇ╝∩╝îjson.Decoder Φâ╜Φç¬σ╖▒µë╛σê░Φ╛╣τòîπÇé
func wcReadFrames(r io.Reader, fn func(wcItem) bool) error {
	dec := json.NewDecoder(r)
	for {
		var n json.Number
		if err := dec.Decode(&n); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var frame []json.RawMessage
		if err := dec.Decode(&frame); err != nil {
			return err
		}
		for _, it := range frame {
			var pair []json.RawMessage
			if json.Unmarshal(it, &pair) != nil || len(pair) < 2 {
				continue
			}
			id, _ := strconv.ParseInt(string(pair[0]), 10, 64)
			if !fn(wcItem{ID: id, Payload: pair[1]}) {
				return nil
			}
		}
	}
}

// wcEvent µÿ»Σ╕ÇΘí╣Σ╕ïΦíî payload τÜäσÉ½Σ╣ëπÇé
type wcEvent struct {
	Line string // σîàµêÉΦÇüµá╝σ╝ÅτÜä wrb.fr Φíî∩╝êµ£ëσåàσ«╣µëìµ£ë∩╝ë
	Ack  bool   // µ£ìσèíτ½»σ»╣ ofs=0 τÜäτí«Φ«ñ∩╝êµ╢êµü» [[]]∩╝ë
	Done bool   // τöƒµêÉσ«îµ»òµáçΦ«░
	End  bool   // µ╡üτ╗ôµ¥ƒ∩╝ê[[null,null,null,[]]] µêû ["close"]∩╝ë
	Err  *wcStatusError
}

// wcClassify Φºúµ₧ÉΣ╕ÇΘí╣Σ╕ïΦíî payloadπÇé
//
// payload µÿ»µÄºσê╢σ╕º∩╝ê["noop"] / ["close"]∩╝ëπÇüΘöÖΦ»»∩╝ê{"__sm__":ΓÇª}∩╝ë∩╝îµêûΦÇàΣ╕ÇΣ╕¬σÅ¬ΦúàΣ╕Çµ¥íµ╢êµü»τÜä
// µò░τ╗ä [msg]πÇéσåàσ«╣µ╢êµü»σ╜óτè╢∩╝Ü[null,[seq,null├ù5,[[flag,[rid],null,[null,null,null,X]]]]]∩╝î
// X σ░▒µÿ»ΦÇüσôìσ║öτÜä inner µò░τ╗ä∩╝¢flag=1 Φí¿τñ║τöƒµêÉσ«îµ»òπÇéτ╗ôµ¥ƒµ╢êµü»µÿ» [null,null,null,[]]πÇé
func wcClassify(p json.RawMessage) wcEvent {
	s := strings.TrimSpace(string(p))
	switch s {
	case `["noop"]`:
		return wcEvent{}
	case `["close"]`:
		return wcEvent{End: true}
	}
	if strings.HasPrefix(s, "{") {
		if e := wcParseStatus(p); e != nil {
			return wcEvent{Err: e}
		}
		return wcEvent{}
	}
	var msgs []json.RawMessage
	if json.Unmarshal(p, &msgs) != nil || len(msgs) == 0 {
		return wcEvent{}
	}
	msg := strings.TrimSpace(string(msgs[0]))
	switch msg {
	case `[null,null,null,[]]`:
		return wcEvent{End: true}
	case `[[]]`:
		return wcEvent{Ack: true}
	}
	var top []json.RawMessage
	if json.Unmarshal([]byte(msg), &top) != nil || len(top) < 2 {
		return wcEvent{}
	}
	var body []json.RawMessage
	if json.Unmarshal(top[1], &body) != nil || len(body) < 7 {
		return wcEvent{}
	}
	var cands [][]json.RawMessage
	if json.Unmarshal(body[6], &cands) != nil || len(cands) == 0 || len(cands[0]) < 4 {
		return wcEvent{}
	}
	ev := wcEvent{Done: strings.TrimSpace(string(cands[0][0])) == "1"}
	var wrap []json.RawMessage
	if json.Unmarshal(cands[0][3], &wrap) != nil || len(wrap) < 4 {
		return ev
	}
	inner := strings.TrimSpace(string(wrap[3]))
	if inner == "" || inner == "null" {
		return ev
	}
	line, _ := json.Marshal([]interface{}{[]interface{}{"wrb.fr", nil, inner}})
	ev.Line = string(line)
	return ev
}

// wcParseStatus Φºúµ₧É {"__sm__":{"status":ΓÇª}}πÇéσ«₧µ╡ïΣ╕ñτºìσ╜óτè╢∩╝Ü
//
//	[[[16,"Request is missing required authentication credentialΓÇª"]]]
//	[[{"error":{"code":400,"message":"Invalid JSON payloadΓÇª"}}]]
func wcParseStatus(p json.RawMessage) *wcStatusError {
	var sm struct {
		SM struct {
			Status [][]json.RawMessage `json:"status"`
		} `json:"__sm__"`
	}
	if json.Unmarshal(p, &sm) != nil || len(sm.SM.Status) == 0 || len(sm.SM.Status[0]) == 0 {
		return nil
	}
	first := sm.SM.Status[0][0]
	var tuple []json.RawMessage
	if json.Unmarshal(first, &tuple) == nil && len(tuple) >= 1 {
		e := &wcStatusError{}
		_ = json.Unmarshal(tuple[0], &e.Code)
		if len(tuple) >= 2 {
			_ = json.Unmarshal(tuple[1], &e.Msg)
		}
		return e
	}
	var obj struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(first, &obj) == nil && obj.Error.Code != 0 {
		return &wcStatusError{Code: obj.Error.Code, Msg: obj.Error.Message}
	}
	return &wcStatusError{Code: 2, Msg: truncate(string(p), 200)}
}

// --- Σ╕╗µ╡üτ¿ï ---

// doWebChannelRequest Φ╡░µû░σìÅΦ««σÅæΣ╕Çµ¼íΦ»╖µ▒é∩╝îΦ┐öσ¢₧σÇ╝Φ╖ƒ doGeminiRequest σ»╣Θ╜É∩╝Ü
// (HTTP τè╢µÇü, ΦÇüµá╝σ╝ÅτÜä raw, TTFB µ»½τºÆ, Set-Cookie, err)πÇéΣ╕ïΦíîΘöÖΦ»»µîë wcStatusError.httpStatus
// µÿáσ░äµêÉτè╢µÇüτáü∩╝îbody µÿ»ΘöÖΦ»»µûçµ£¼∩╝îΦ«⌐Σ╕èσ▒éτÜäΘçìΦ»òσÆî cookie σüÑσ║╖σ║ªΘÇ╗Φ╛æσÄƒµá╖τöƒµòêπÇé
func doWebChannelRequest(ctx context.Context, r wcRequest, proxyURL string, onLine func(string) error) (int, []byte, int64, []string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	callerCtx := ctx
	sendAt := time.Now()
	timeout := time.Duration(rtCfg().RequestTimeout) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ctx = reqCtx
	apiKey, err := webChannelAPIKey(ctx, proxyURL)
	if err != nil {
		return 0, nil, 0, nil, err
	}

	var setCookie []string
	var setCookieMu sync.Mutex
	keepCookies := func(sc []string) {
		setCookieMu.Lock()
		setCookie = append(setCookie, sc...)
		setCookieMu.Unlock()
	}

	// 1) µÅíµëï
	rid := int64(10000 + rand.Intn(80000))
	hsURL := fmt.Sprintf("%s?VER=8&RID=%d&CVER=22&X-HTTP-Session-Id=gsessionid&$httpHeaders=%s&zx=%s&t=1",
		wcEndpoint, rid, url.QueryEscape(wcHTTPHeaders(apiKey, r)), wcZX())
	rid++
	hs, err := wcSend(ctx, "POST", hsURL, "count=0", r.Cookie, proxyURL)
	if err != nil {
		return 0, nil, 0, nil, err
	}
	keepCookies(hs.setCookie)
	hsBody, _ := io.ReadAll(io.LimitReader(hs.body, 1<<20))
	hs.body.Close()
	if hs.status != 200 {
		return hs.status, hsBody, 0, setCookie, nil
	}
	var sid string
	_ = wcReadFrames(strings.NewReader(string(hsBody)), func(it wcItem) bool {
		var arr []interface{}
		if json.Unmarshal(it.Payload, &arr) == nil && len(arr) >= 2 && arr[0] == "c" {
			sid, _ = arr[1].(string)
			return false
		}
		return true
	})
	gsid := hs.sessionID
	if sid == "" || gsid == "" {
		return 502, []byte("processSession µÅíµëïµ▓íµï┐σê░Σ╝ÜΦ»¥: " + truncate(string(hsBody), 200)), 0, setCookie, nil
	}
	sess := fmt.Sprintf("gsessionid=%s&SID=%s", url.QueryEscape(gsid), url.QueryEscape(sid))

	// 2) Σ╕ïΦíî∩╝Üσìòτï¼ goroutine Φ»╗σ╕º∩╝îµ£ìσèíτ½»σà│Φ┐₧µÄÑσ░▒σ╕ª AID ΘçìΦ┐₧∩╝îτ¢┤σê░µ╡üτ╗ôµ¥ƒµêûΦ╢àµù╢πÇé
	var lastID atomic.Int64
	events := make(chan wcEvent, 64)
	getErr := make(chan error, 1)
	getReady := make(chan struct{})
	var readyOnce sync.Once
	go func() {
		defer close(events)
		for ctx.Err() == nil {
			gURL := fmt.Sprintf("%s?%s&VER=8&RID=rpc&AID=%d&CI=0&TYPE=xmlhttp&zx=%s&t=1",
				wcEndpoint, sess, lastID.Load(), wcZX())
			g, err := wcSend(ctx, "GET", gURL, "", r.Cookie, proxyURL)
			if err != nil {
				getErr <- err
				return
			}
			keepCookies(g.setCookie)
			if g.status != 200 {
				b, _ := io.ReadAll(io.LimitReader(g.body, 4096))
				g.body.Close()
				getErr <- fmt.Errorf("processSession Σ╕ïΦíî HTTP %d: %s", g.status, truncate(string(b), 200))
				return
			}
			readyOnce.Do(func() { close(getReady) })
			ended := false
			rerr := wcReadFrames(g.body, func(it wcItem) bool {
				if it.ID > lastID.Load() {
					lastID.Store(it.ID)
				}
				ev := wcClassify(it.Payload)
				if ev.Line == "" && !ev.Done && !ev.End && !ev.Ack && ev.Err == nil {
					return true
				}
				select {
				case events <- ev:
				case <-ctx.Done():
					return false
				}
				if ev.End || ev.Err != nil {
					ended = true
					return false
				}
				return true
			})
			g.body.Close()
			if ended {
				return
			}
			if rerr != nil && ctx.Err() == nil {
				getErr <- rerr
				return
			}
		}
	}()

	// 3) Σ╕èΦíî
	post := func(ofs int, data interface{}) error {
		j, err := json.Marshal(data)
		if err != nil {
			return err
		}
		n := atomic.AddInt64(&rid, 1) - 1
		pURL := fmt.Sprintf("%s?VER=8&%s&RID=%d&AID=%d&zx=%s&t=1", wcEndpoint, sess, n, lastID.Load(), wcZX())
		resp, err := wcSend(ctx, "POST", pURL,
			fmt.Sprintf("count=1&ofs=%d&req0___data__=%s", ofs, url.QueryEscape(string(j))), r.Cookie, proxyURL)
		if err != nil {
			return err
		}
		keepCookies(resp.setCookie)
		b, _ := io.ReadAll(io.LimitReader(resp.body, 4096))
		resp.body.Close()
		if resp.status != 200 {
			return fmt.Errorf("processSession Σ╕èΦíî ofs=%d HTTP %d: %s", ofs, resp.status, truncate(string(b), 200))
		}
		return nil
	}
	meta := []interface{}{1, r.HexID, "en", uuid.NewString()}
	ofs0 := []interface{}{[]interface{}{meta, 0, nil, nil, nil, nil, nil,
		[]interface{}{nil, nil, nil, nil, []interface{}{r.Inner, nil, nil, 1}}}}
	ofs1 := []interface{}{nil, []interface{}{1, nil, nil, nil, nil, nil, nil, nil, []interface{}{r.Prompt}}}
	ofs2 := []interface{}{nil, nil, nil, []interface{}{1}}
	// σàêτ¡ëΣ╕ïΦíîσ╗║τ½ï∩╝Üofs=0 τÜäτí«Φ«ñΦªüΣ╗ÄΣ╕ïΦíîµö╢∩╝îΣ╕ïΦíîµ▓íσ╗║τ½ïσ░▒τ¡ëΣ╕ìσê░πÇé
	select {
	case <-getReady:
	case e := <-getErr:
		return 0, nil, 0, setCookie, e
	case <-ctx.Done():
		if callerCtx.Err() != nil {
			return 0, nil, 0, setCookie, callerCtx.Err()
		}
		return 0, nil, 0, setCookie, fmt.Errorf("processSession timeout after %s: %w", timeout, errUpstreamTimeout)
	}
	if err := post(0, ofs0); err != nil {
		return 0, nil, 0, setCookie, err
	}

	// 4) µö╢Σ╕ïΦíî∩╝îτ¢┤σê░τ╗ôµ¥ƒσ╕ºπÇéµ¡úµûç∩╝êofs=1∩╝ëΦªüτ¡ëΣ╕ïΦíîσ¢₧Σ║åσ»╣ ofs=0 τÜäτí«Φ«ñ∩╝ê[[]]∩╝ëσåìσÅæ∩╝Ü
	// µèóσ£¿τí«Φ«ñΣ╣ïσëìσÅæ∩╝îµ£ìσèíτ½»σÅ¬σ¢₧Σ╝ÜΦ»¥ id σÆî ridπÇüΣ╕ìτöƒµêÉ∩╝êσ«₧µ╡ïµù╢µ£ëµù╢µùá∩╝îµÿ»µù╢σ║Åτ½₧Σ║ë∩╝ëπÇé
	// τí«Φ«ñΣ╕Çτ¢┤Σ╕ìµ¥Ñσ░▒µîëΦ╢àµù╢ΦíÑσÅæ∩╝îσàìσ╛ùσìíµ¡╗πÇé
	var raw strings.Builder
	var ttfb int64 = -1
	closing := false
	promptSent := false
	sendPrompt := func() error {
		promptSent = true
		select {
		case <-time.After(wcPromptGap):
		case <-ctx.Done():
			return ctx.Err()
		}
		return post(1, ofs1)
	}
	ackTimer := time.NewTimer(wcAckWait)
	defer ackTimer.Stop()
	for {
		select {
		case <-ackTimer.C:
			if !promptSent {
				if err := sendPrompt(); err != nil {
					return 0, nil, 0, setCookie, err
				}
			}
			continue
		case ev, ok := <-events:
			if !ok {
				select {
				case e := <-getErr:
					return 0, []byte(raw.String()), ttfbOr(ttfb, sendAt), setCookie, e
				default:
				}
				if ctx.Err() != nil {
					if callerCtx.Err() != nil {
						return 0, []byte(raw.String()), ttfbOr(ttfb, sendAt), setCookie, callerCtx.Err()
					}
					return 0, []byte(raw.String()), ttfbOr(ttfb, sendAt), setCookie,
						fmt.Errorf("processSession timeout after %s: %w", timeout, errUpstreamTimeout)
				}
				return 200, []byte(raw.String()), ttfbOr(ttfb, sendAt), setCookie, nil
			}
			if ev.Err != nil {
				return ev.Err.httpStatus(), []byte(ev.Err.Error()), ttfbOr(ttfb, sendAt), setCookie, nil
			}
			if ev.Ack && !promptSent {
				if err := sendPrompt(); err != nil {
					return 0, nil, 0, setCookie, err
				}
			}
			if ev.Line != "" {
				if ttfb < 0 {
					ttfb = time.Since(sendAt).Milliseconds()
				}
				raw.WriteString(ev.Line)
				raw.WriteByte('\n')
				if onLine != nil {
					if err := onLine(ev.Line); err != nil {
						return 200, []byte(raw.String()), ttfb, setCookie, err
					}
				}
			}
			if ev.Done && !closing {
				// µö╢σ░╛Σ┐íσÅ╖σ┐àΘí╗τ¡ëτöƒµêÉσ«îµ»òσåìσÅæ∩╝îµù⌐σÅæΣ╝Üµèèµ¡úµûçµÄÉµÄë∩╝êΦºüµûçΣ╗╢σñ┤∩╝ëπÇé
				closing = true
				go func() { _ = post(2, ofs2) }()
			}
			if ev.End {
				return 200, []byte(raw.String()), ttfbOr(ttfb, sendAt), setCookie, nil
			}
		case <-ctx.Done():
			if callerCtx.Err() != nil {
				return 0, []byte(raw.String()), ttfbOr(ttfb, sendAt), setCookie, callerCtx.Err()
			}
			return 0, []byte(raw.String()), ttfbOr(ttfb, sendAt), setCookie,
				fmt.Errorf("processSession timeout after %s: %w", timeout, errUpstreamTimeout)
		}
	}
}

func ttfbOr(ttfb int64, start time.Time) int64 {
	if ttfb >= 0 {
		return ttfb
	}
	return time.Since(start).Milliseconds()
}

// wcInnerWithoutPrompt σñìσê╢Σ╕ÇΣ╗╜ inner∩╝îµèèµ¡úµûçµº╜µ╕àτ⌐║∩╝Üµ╡ÅΦºêσÖ¿σ£¿ ofs=0 σÅæτ⌐║µ¡úµûç∩╝îµ¡úµûçΦ╡░ ofs=1πÇé
func wcInnerWithoutPrompt(inner []interface{}) []interface{} {
	out := append([]interface{}(nil), inner...)
	if first, ok := out[0].([]interface{}); ok && len(first) > 0 {
		f := append([]interface{}(nil), first...)
		f[0] = ""
		out[0] = f
	}
	return out
}
