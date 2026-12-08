package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const kunciGeminiUji = "AIzaSyRAHASIA_gemini_0123456789abcdef"

type rekam struct {
	metode string
	path   string
	header http.Header
	body   map[string]any
	jumlah int
}

func serverUji(t *testing.T, r *rekam, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		isi, _ := io.ReadAll(req.Body)
		r.metode, r.path, r.header = req.Method, req.URL.Path, req.Header.Clone()
		r.body = nil
		_ = json.Unmarshal(isi, &r.body)
		r.jumlah++
		h(w, req)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func jawab(status int, isi string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, isi)
	}
}

func geminiSukses(teks string) string {
	b, _ := json.Marshal(map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"parts": []any{
				// Pemikiran sengaja memuat kurung kurawal. Bila ikut tergabung ke jawaban,
				// ekstraksi JSON gagal, jadi uji ini membuktikan bagian thought dibuang.
				map[string]any{"text": "pikiran internal {\"nominal\": 1}", "thought": true},
				map[string]any{"text": teks},
			}},
			"finishReason": "STOP",
		}},
		"usageMetadata": map[string]any{"promptTokenCount": 811, "candidatesTokenCount": 37},
	})
	return string(b)
}

func geminiUji(t *testing.T, srv *httptest.Server, level string) *Gemini {
	t.Helper()
	g, err := BaruGemini(kunciGeminiUji, "gemini-uji-flash", level, OpsiHTTP{DasarURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func galatDari(t *testing.T, err error) *Galat {
	t.Helper()
	var g *Galat
	if !errors.As(err, &g) {
		t.Fatalf("seharusnya *Galat, dapat %T: %v", err, err)
	}
	return g
}

func TestGeminiBentukPermintaan(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, jawab(200, geminiSukses(`{"adalah_nota":true,"nominal":15000}`)))
	p := permintaanUji()
	if _, err := geminiUji(t, srv, "").Hasilkan(context.Background(), p); err != nil {
		t.Fatal(err)
	}

	if r.metode != "POST" || r.path != "/v1beta/models/gemini-uji-flash:generateContent" {
		t.Errorf("alamat salah: %s %s", r.metode, r.path)
	}
	if r.header.Get("x-goog-api-key") != kunciGeminiUji {
		t.Error("kunci harus lewat header x-goog-api-key")
	}
	if _, ada := r.header["Authorization"]; ada {
		t.Error("kunci tidak boleh dikirim di header Authorization")
	}

	konten := r.body["contents"].([]any)[0].(map[string]any)
	bagian := konten["parts"].([]any)
	inline := bagian[0].(map[string]any)["inlineData"].(map[string]any)
	if inline["mimeType"] != MIMEJPEG || inline["data"] != base64.StdEncoding.EncodeToString(p.Berkas.Isi) {
		t.Errorf("berkas harus di bagian pertama sebagai inlineData base64: %v", inline)
	}
	if bagian[1].(map[string]any)["text"] != p.Instruksi {
		t.Error("instruksi harus di bagian kedua")
	}
	gc := r.body["generationConfig"].(map[string]any)
	skema, _ := gc["responseJsonSchema"].(map[string]any)
	if gc["responseMimeType"] != "application/json" || skema["type"] != "object" || skema["properties"] == nil {
		t.Errorf("konfigurasi keluaran JSON salah: %v", gc)
	}
	if gc["maxOutputTokens"].(float64) != tokenKeluaranGemini {
		t.Errorf("batas token bawaan salah: %v", gc["maxOutputTokens"])
	}
	if _, ada := gc["thinkingConfig"]; ada {
		t.Error("thinkingConfig tidak boleh dikirim bila level kosong")
	}
}

func TestGeminiLevelBerpikirDanBatasTokenKustom(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, jawab(200, geminiSukses(`{"adalah_nota":false}`)))
	p := permintaanUji()
	p.TokenKeluaranMaks = 512
	p.Berkas = nil
	if _, err := geminiUji(t, srv, "low").Hasilkan(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	gc := r.body["generationConfig"].(map[string]any)
	if gc["thinkingConfig"].(map[string]any)["thinkingLevel"] != "low" || gc["maxOutputTokens"].(float64) != 512 {
		t.Errorf("level dan batas token kustom tidak terkirim: %v", gc)
	}
	bagian := r.body["contents"].([]any)[0].(map[string]any)["parts"].([]any)
	if len(bagian) != 1 {
		t.Errorf("tanpa berkas hanya ada satu bagian teks, dapat %d", len(bagian))
	}
}

func TestGeminiSuksesMengabaikanBagianPemikiran(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, jawab(200, geminiSukses("```json\n{\"adalah_nota\":true,\"nominal\":15000}\n```")))
	h, err := geminiUji(t, srv, "").Hasilkan(context.Background(), permintaanUji())
	if err != nil {
		t.Fatal(err)
	}
	var isi map[string]any
	if json.Unmarshal(h.JSON, &isi) != nil || isi["nominal"].(float64) != 15000 {
		t.Errorf("JSON hasil salah: %s", h.JSON)
	}
	if strings.Contains(string(h.JSON), "pikiran internal") {
		t.Error("teks pemikiran tidak boleh ikut ke hasil")
	}
	if h.Penyedia != "gemini" || h.Model != "gemini-uji-flash" || h.TokenMasuk != 811 || h.TokenKeluar != 37 {
		t.Errorf("metadata hasil salah: %+v", h)
	}
}

func TestGeminiKlasifikasiGalat(t *testing.T) {
	kasus := []struct {
		nama   string
		status int
		badan  string
		header map[string]string
		jenis  Jenis
		tunggu time.Duration
		harian bool
	}{
		{"429 dengan retryDelay", 429, `{"error":{"code":429,"message":"kuota","status":"RESOURCE_EXHAUSTED","details":[{"@type":"x/RetryInfo","retryDelay":"17s"}]}}`, nil, JenisBatas, 17 * time.Second, false},
		{"429 kuota harian", 429, `{"error":{"message":"habis","details":[{"violations":[{"quotaId":"GenerateRequestsPerDayPerProjectPerModel-FreeTier"}]},{"retryDelay":"40.5s"}]}}`, nil, JenisBatas, 40500 * time.Millisecond, true},
		{"429 dengan Retry-After", 429, `{"error":{"message":"pelan"}}`, map[string]string{"Retry-After": "9"}, JenisBatas, 9 * time.Second, false},
		{"429 tanpa petunjuk", 429, `{}`, nil, JenisBatas, 0, false},
		{"400 kunci tidak valid lewat reason saja", 400, `{"error":{"message":"Request contains an invalid argument.","status":"INVALID_ARGUMENT","details":[{"reason":"API_KEY_INVALID"}]}}`, nil, JenisKonfigurasi, 0, false},
		{"400 kunci tidak valid lewat pesan", 400, `{"error":{"message":"API key not valid. Please pass a valid API key."}}`, nil, JenisKonfigurasi, 0, false},
		{"400 biasa", 400, `{"error":{"message":"Unable to process input image","status":"INVALID_ARGUMENT"}}`, nil, JenisDitolak, 0, false},
		{"403", 403, `{"error":{"message":"izin ditolak"}}`, nil, JenisKonfigurasi, 0, false},
		{"404 model tidak ada", 404, `{"error":{"message":"models/x is not found"}}`, nil, JenisKonfigurasi, 0, false},
		{"500", 500, `{"error":{"message":"internal"}}`, nil, JenisSementara, 0, false},
		{"503 bukan JSON", 503, `<html>maintenance</html>`, nil, JenisSementara, 0, false},
	}
	for _, k := range kasus {
		t.Run(k.nama, func(t *testing.T) {
			var r rekam
			srv := serverUji(t, &r, func(w http.ResponseWriter, _ *http.Request) {
				for h, v := range k.header {
					w.Header().Set(h, v)
				}
				jawab(k.status, k.badan)(w, nil)
			})
			_, err := geminiUji(t, srv, "").Hasilkan(context.Background(), permintaanUji())
			g := galatDari(t, err)
			if g.Jenis != k.jenis || g.Tunggu != k.tunggu || g.HarianHabis != k.harian || g.Status != k.status {
				t.Errorf("dapat jenis=%s tunggu=%v harian=%v status=%d, seharusnya jenis=%s tunggu=%v harian=%v status=%d",
					g.Jenis, g.Tunggu, g.HarianHabis, g.Status, k.jenis, k.tunggu, k.harian, k.status)
			}
		})
	}
}

func TestGeminiKeluaranBuruk(t *testing.T) {
	kasus := map[string]string{
		"terpotong karena batas token": `{"candidates":[{"content":{"parts":[{"text":"{\"a\":"}]},"finishReason":"MAX_TOKENS"}]}`,
		"diblokir keamanan":            `{"candidates":[{"finishReason":"SAFETY"}]}`,
		"permintaan diblokir":          `{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"}}`,
		"tanpa kandidat":               `{}`,
		"teks bukan JSON":              geminiSukses("maaf, saya tidak bisa"),
		"badan bukan JSON":             `<html>`,
		"array bukan objek":            geminiSukses(`[1,2]`),
		// Kebijakan: berhenti dengan alasan selain STOP tidak dipercaya walau teksnya kebetulan JSON utuh
		"berhenti karena SAFETY dengan JSON utuh":     `{"candidates":[{"content":{"parts":[{"text":"{\"adalah_nota\":true}"}]},"finishReason":"SAFETY"}]}`,
		"berhenti karena MAX_TOKENS dengan JSON utuh": `{"candidates":[{"content":{"parts":[{"text":"{\"adalah_nota\":true}"}]},"finishReason":"MAX_TOKENS"}]}`,
	}
	for nama, badan := range kasus {
		var r rekam
		srv := serverUji(t, &r, jawab(200, badan))
		_, err := geminiUji(t, srv, "").Hasilkan(context.Background(), permintaanUji())
		if g := galatDari(t, err); g.Jenis != JenisKeluaranBuruk {
			t.Errorf("%s: seharusnya keluaran buruk, dapat %s", nama, g.Jenis)
		}
	}
}

func TestGeminiKunciTidakBocorDiGalat(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, func(w http.ResponseWriter, req *http.Request) {
		jawab(400, `{"error":{"message":"kunci `+req.Header.Get("x-goog-api-key")+` salah"}}`)(w, req)
	})
	_, err := geminiUji(t, srv, "").Hasilkan(context.Background(), permintaanUji())
	if strings.Contains(err.Error(), "RAHASIA") || strings.Contains(err.Error(), kunciGeminiUji) {
		t.Errorf("kunci bocor di pesan galat: %v", err)
	}
	if !strings.Contains(err.Error(), "[kunci]") {
		t.Errorf("kunci seharusnya ditutup, dapat: %v", err)
	}
}

func TestGeminiGalatJaringanDanKonteks(t *testing.T) {
	// Server mati: gangguan sementara, dan pesan tidak memuat alamat
	mati := httptest.NewServer(http.NotFoundHandler())
	alamat := mati.URL
	mati.Close()
	g, _ := BaruGemini(kunciGeminiUji, "gemini-uji-flash", "", OpsiHTTP{DasarURL: alamat})
	_, err := g.Hasilkan(context.Background(), permintaanUji())
	if ge := galatDari(t, err); ge.Jenis != JenisSementara || strings.Contains(err.Error(), alamat) {
		t.Errorf("server mati: jenis %s, galat %v", ge.Jenis, err)
	}

	// Server lambat melewati timeout klien: gangguan sementara
	lepas := make(chan struct{})
	var r rekam
	lambat := serverUji(t, &r, func(http.ResponseWriter, *http.Request) { <-lepas })
	t.Cleanup(func() { close(lepas) })
	g2, _ := BaruGemini(kunciGeminiUji, "gemini-uji-flash", "", OpsiHTTP{DasarURL: lambat.URL, Waktu: 100 * time.Millisecond})
	_, err = g2.Hasilkan(context.Background(), permintaanUji())
	if ge := galatDari(t, err); ge.Jenis != JenisSementara {
		t.Errorf("timeout klien: jenis %s", ge.Jenis)
	}

	// Konteks pemanggil dibatalkan: dikembalikan apa adanya, bukan galat penyedia
	ctx, batal := context.WithCancel(context.Background())
	batal()
	_, err = g2.Hasilkan(ctx, permintaanUji())
	var ge *Galat
	if !errors.Is(err, context.Canceled) || errors.As(err, &ge) {
		t.Errorf("pembatalan konteks harus dikembalikan sebagai context.Canceled, dapat %v", err)
	}
}

func TestGeminiTidakMengikutiRedirect(t *testing.T) {
	var tujuan, asal rekam
	srvTujuan := serverUji(t, &tujuan, jawab(200, geminiSukses(`{"a":1}`)))
	srvAsal := serverUji(t, &asal, func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, srvTujuan.URL+"/curi", http.StatusTemporaryRedirect)
	})
	_, err := geminiUji(t, srvAsal, "").Hasilkan(context.Background(), permintaanUji())
	if err == nil || tujuan.jumlah != 0 {
		t.Errorf("redirect tidak boleh diikuti (kunci bisa bocor): tujuan menerima %d, galat %v", tujuan.jumlah, err)
	}
}

func TestGeminiMampuDanValidasiKonstruktor(t *testing.T) {
	g, _ := BaruGemini(kunciGeminiUji, "gemini-uji-flash", "")
	for _, mime := range []string{MIMEJPEG, MIMEPNG, MIMEWEBP, MIMEHEIC, MIMEPDF} {
		if !g.Mampu(mime, 1000) {
			t.Errorf("Gemini harus mampu membaca %s", mime)
		}
	}
	if g.Mampu("image/gif", 1000) || g.Mampu(MIMEJPEG, 0) || g.Mampu(MIMEJPEG, batasBerkasGemini+1) {
		t.Error("jenis asing, berkas kosong, dan berkas melebihi batas harus ditolak")
	}
	if !g.Mampu(MIMEPDF, batasBerkasGemini) {
		t.Error("berkas tepat di batas harus diterima")
	}

	for nama, fn := range map[string]func() error{
		"kunci kosong":   func() error { _, e := BaruGemini(" ", "gemini-uji-flash", ""); return e },
		"model berspasi": func() error { _, e := BaruGemini(kunciGeminiUji, "gemini x", ""); return e },
		"model berpath":  func() error { _, e := BaruGemini(kunciGeminiUji, "../models/x", ""); return e },
		"model berkueri": func() error { _, e := BaruGemini(kunciGeminiUji, "x?key=1", ""); return e },
		"alamat http": func() error {
			_, e := BaruGemini(kunciGeminiUji, "gemini-x", "", OpsiHTTP{DasarURL: "http://evil.example"})
			return e
		},
	} {
		if fn() == nil {
			t.Errorf("%s: seharusnya ditolak", nama)
		}
	}
	if s := g.String(); strings.Contains(s, "RAHASIA") {
		t.Errorf("String() tidak boleh memuat kunci: %s", s)
	}
}

func gemmaUji(t *testing.T, srv *httptest.Server, level string) *Gemini {
	t.Helper()
	g, err := BaruGemini(kunciGeminiUji, "gemma-4-31b-it", level, OpsiHTTP{DasarURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestGemmaMemakaiSkemaDiInstruksiBukanModeJSONBawaan(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, jawab(200, geminiSukses("```json\n{\"adalah_nota\":true,\"nominal\":15000}\n```")))
	p := permintaanUji()
	// Level berpikir diisi, dan untuk Gemma tidak boleh ikut terkirim
	h, err := gemmaUji(t, srv, "low").Hasilkan(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if r.path != "/v1beta/models/gemma-4-31b-it:generateContent" {
		t.Errorf("alamat salah: %s", r.path)
	}
	gc := r.body["generationConfig"].(map[string]any)
	for _, terlarang := range []string{"responseMimeType", "responseJsonSchema", "thinkingConfig"} {
		if _, ada := gc[terlarang]; ada {
			t.Errorf("Gemma tidak boleh menerima %s", terlarang)
		}
	}
	bagian := r.body["contents"].([]any)[0].(map[string]any)["parts"].([]any)
	if bagian[0].(map[string]any)["inlineData"] == nil {
		t.Error("gambar tetap harus di bagian pertama")
	}
	teks := bagian[1].(map[string]any)["text"].(string)
	if !strings.HasPrefix(teks, p.Instruksi) || !strings.Contains(teks, `"adalah_nota"`) || !strings.Contains(teks, "HANYA dengan satu objek JSON") {
		t.Errorf("instruksi harus memuat teks asli, aturan JSON, dan skema: %s", teks)
	}
	if string(h.JSON) != `{"adalah_nota":true,"nominal":15000}` || h.Model != "gemma-4-31b-it" {
		t.Errorf("hasil salah: %s %+v", h.JSON, h)
	}
}

func TestGeminiTetapMemakaiModeJSONBawaan(t *testing.T) {
	// Pastikan perubahan untuk Gemma tidak menggeser perilaku model Gemini
	var r rekam
	srv := serverUji(t, &r, jawab(200, geminiSukses(`{"adalah_nota":true}`)))
	if _, err := geminiUji(t, srv, "low").Hasilkan(context.Background(), permintaanUji()); err != nil {
		t.Fatal(err)
	}
	gc := r.body["generationConfig"].(map[string]any)
	if gc["responseMimeType"] != "application/json" || gc["responseJsonSchema"] == nil || gc["thinkingConfig"] == nil {
		t.Errorf("model Gemini harus tetap memakai mode JSON bawaan: %v", gc)
	}
	teks := r.body["contents"].([]any)[0].(map[string]any)["parts"].([]any)[1].(map[string]any)["text"].(string)
	if teks != permintaanUji().Instruksi {
		t.Errorf("instruksi Gemini tidak boleh diubah: %s", teks)
	}
}

func TestGemmaMampuHanyaGambarUmum(t *testing.T) {
	g, err := BaruGemini(kunciGeminiUji, "gemma-4-26b-a4b-it", "")
	if err != nil {
		t.Fatalf("id model Gemma harus diterima: %v", err)
	}
	for _, mime := range []string{MIMEJPEG, MIMEPNG, MIMEWEBP} {
		if !g.Mampu(mime, 1000) {
			t.Errorf("Gemma harus mampu membaca %s", mime)
		}
	}
	for nama, ok := range map[string]bool{
		"heic":        g.Mampu(MIMEHEIC, 1000),
		"pdf":         g.Mampu(MIMEPDF, 1000),
		"kosong":      g.Mampu(MIMEJPEG, 0),
		"melebihi":    g.Mampu(MIMEJPEG, batasBerkasGemini+1),
		"jenis asing": g.Mampu("image/gif", 1000),
	} {
		if ok {
			t.Errorf("%s seharusnya tidak didukung Gemma", nama)
		}
	}
}
