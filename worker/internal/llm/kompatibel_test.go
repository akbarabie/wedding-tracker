package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	kunciGroqUji = "gsk_RAHASIA_groq_0123456789abcdefghij"
	kunciORUji   = "sk-or-v1-RAHASIA_or_0123456789abcdef"
)

func pilihanSukses(konten any, selesai string) string {
	b, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": konten}, "finish_reason": selesai}},
		"usage":   map[string]any{"prompt_tokens": 2400, "completion_tokens": 55},
	})
	return string(b)
}

func groqUji(t *testing.T, srv string, model string) *Kompatibel {
	t.Helper()
	k, err := BaruGroq(kunciGroqUji, model, OpsiHTTP{DasarURL: srv})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestGroqBentukPermintaan(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, jawab(200, pilihanSukses(`{"adalah_nota":true}`, "stop")))
	p := permintaanUji()
	if _, err := groqUji(t, srv.URL, "qwen/qwen3.8-27b").Hasilkan(context.Background(), p); err != nil {
		t.Fatal(err)
	}

	if r.metode != "POST" || r.path != "/chat/completions" {
		t.Errorf("alamat salah: %s %s", r.metode, r.path)
	}
	if r.header.Get("Authorization") != "Bearer "+kunciGroqUji {
		t.Error("kunci harus lewat header Authorization Bearer")
	}
	if r.body["model"] != "qwen/qwen3.8-27b" {
		t.Errorf("model salah: %v", r.body["model"])
	}
	pesan := r.body["messages"].([]any)[0].(map[string]any)
	konten := pesan["content"].([]any)
	gambar := konten[0].(map[string]any)
	wajib := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(p.Berkas.Isi)
	if gambar["type"] != "image_url" || gambar["image_url"].(map[string]any)["url"] != wajib {
		t.Errorf("gambar harus bagian pertama berupa data URI base64: %v", gambar)
	}
	teks, _ := konten[1].(map[string]any)["text"].(string)
	if !strings.HasPrefix(teks, p.Instruksi) || !strings.Contains(teks, "persis nama field") || !strings.Contains(teks, `"adalah_nota"`) {
		t.Errorf("instruksi harus di bagian kedua, memuat teks asli, aturan JSON, dan skema: %s", teks)
	}
	rf := r.body["response_format"].(map[string]any)
	js := rf["json_schema"].(map[string]any)
	if rf["type"] != "json_schema" || js["name"] != "nota" || js["schema"].(map[string]any)["type"] != "object" {
		t.Errorf("response_format salah: %v", rf)
	}
	if r.body["max_completion_tokens"].(float64) != 1024 {
		t.Errorf("batas token bawaan Groq salah: %v", r.body["max_completion_tokens"])
	}
	if _, ada := r.body["max_tokens"]; ada {
		t.Error("Groq memakai max_completion_tokens, bukan max_tokens")
	}
	if r.body["reasoning_effort"] != "none" || r.body["reasoning_format"] != "hidden" {
		t.Errorf("model qwen harus tanpa berpikir dengan format hidden: %v %v", r.body["reasoning_effort"], r.body["reasoning_format"])
	}
}

func TestGroqParameterBerpikirHanyaUntukQwen(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, jawab(200, pilihanSukses(`{"a":1}`, "stop")))
	if _, err := groqUji(t, srv.URL, "openai/gpt-oss-20b").Hasilkan(context.Background(), permintaanUji()); err != nil {
		t.Fatal(err)
	}
	if _, ada := r.body["reasoning_effort"]; ada {
		t.Error("model non-qwen tidak boleh menerima reasoning_effort none (nilainya tidak berlaku)")
	}
	if _, ada := r.body["reasoning_format"]; ada {
		t.Error("model non-qwen tidak boleh menerima reasoning_format")
	}
}

func TestOpenRouterBentukPermintaan(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, jawab(200, pilihanSukses(`{"adalah_nota":true}`, "stop")))
	o, err := BaruOpenRouter(kunciORUji, "openrouter/free", OpsiHTTP{DasarURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	p := permintaanUji()
	p.TokenKeluaranMaks = 700
	if _, err := o.Hasilkan(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	teksOR := r.body["messages"].([]any)[0].(map[string]any)["content"].([]any)[1].(map[string]any)["text"].(string)
	if !strings.Contains(teksOR, `"adalah_nota"`) {
		t.Error("OpenRouter juga harus menerima skema di instruksi")
	}
	if r.body["model"] != "openrouter/free" || r.body["max_tokens"].(float64) != 700 {
		t.Errorf("model atau batas token salah: %v %v", r.body["model"], r.body["max_tokens"])
	}
	if _, ada := r.body["max_completion_tokens"]; ada {
		t.Error("OpenRouter memakai max_tokens")
	}
	if _, ada := r.body["reasoning_effort"]; ada {
		t.Error("OpenRouter tidak boleh menerima parameter khusus Groq")
	}
}

func TestKompatibelTanpaBerkasMengirimTeksBiasa(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, jawab(200, pilihanSukses(`{"a":1}`, "stop")))
	p := permintaanUji()
	p.Berkas = nil
	if _, err := groqUji(t, srv.URL, "qwen/qwen3.8-27b").Hasilkan(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	teks, ok := r.body["messages"].([]any)[0].(map[string]any)["content"].(string)
	if !ok || !strings.HasPrefix(teks, p.Instruksi) || !strings.Contains(teks, `"adalah_nota"`) {
		t.Errorf("tanpa berkas, isi pesan berupa string instruksi beserta skema: %v", teks)
	}
}

func TestKompatibelUraianJawaban(t *testing.T) {
	kasus := map[string]any{
		"string polos":       `{"adalah_nota":true}`,
		"pagar kode":         "```json\n{\"adalah_nota\":true}\n```",
		"blok pemikiran":     "<think>hmm</think>{\"adalah_nota\":true}",
		"daftar bagian teks": []any{map[string]any{"type": "text", "text": `{"adalah_nota":`}, map[string]any{"type": "text", "text": `true}`}},
	}
	for nama, konten := range kasus {
		var r rekam
		srv := serverUji(t, &r, jawab(200, pilihanSukses(konten, "stop")))
		h, err := groqUji(t, srv.URL, "qwen/qwen3.8-27b").Hasilkan(context.Background(), permintaanUji())
		if err != nil {
			t.Errorf("%s: %v", nama, err)
			continue
		}
		if string(h.JSON) != `{"adalah_nota":true}` || h.TokenMasuk != 2400 || h.TokenKeluar != 55 || h.Penyedia != "groq" {
			t.Errorf("%s: hasil salah: %s %+v", nama, h.JSON, h)
		}
	}
}

func TestKompatibelKeluaranBuruk(t *testing.T) {
	kasus := map[string]string{
		"terpotong karena batas token": pilihanSukses(`{"a":`, "length"),
		// Kebijakan: finish_reason length tidak dipercaya walau teksnya kebetulan JSON utuh
		"length dengan JSON utuh": pilihanSukses(`{"adalah_nota":true}`, "length"),
		"teks bukan JSON":         pilihanSukses("maaf tidak bisa", "stop"),
		"tanpa pilihan":           `{"choices":[]}`,
		"konten null":             `{"choices":[{"message":{"content":null},"finish_reason":"stop"}]}`,
		"badan bukan JSON":        `<html>`,
	}
	for nama, badan := range kasus {
		var r rekam
		srv := serverUji(t, &r, jawab(200, badan))
		_, err := groqUji(t, srv.URL, "qwen/qwen3.8-27b").Hasilkan(context.Background(), permintaanUji())
		if g := galatDari(t, err); g.Jenis != JenisKeluaranBuruk {
			t.Errorf("%s: seharusnya keluaran buruk, dapat %s", nama, g.Jenis)
		}
	}
}

func TestKompatibelKlasifikasiGalat(t *testing.T) {
	kasus := []struct {
		nama   string
		status int
		badan  string
		header map[string]string
		jenis  Jenis
		tunggu time.Duration
		harian bool
	}{
		{"429 dengan Retry-After", 429, `{"error":{"message":"Rate limit reached on tokens per minute (TPM)"}}`, map[string]string{"retry-after": "12"}, JenisBatas, 12 * time.Second, false},
		{"429 token harian Groq", 429, `{"error":{"message":"Rate limit reached for model on tokens per day (TPD)"}}`, nil, JenisBatas, 0, true},
		{"429 harian OpenRouter", 429, `{"error":{"message":"Rate limit exceeded: free-models-per-day","code":429}}`, nil, JenisBatas, 0, true},
		{"401", 401, `{"error":{"message":"Invalid API Key"}}`, nil, JenisKonfigurasi, 0, false},
		{"402 kredit OpenRouter", 402, `{"error":{"message":"Insufficient credits"}}`, nil, JenisKonfigurasi, 0, false},
		{"404 model hilang", 404, `{"error":{"message":"model not found"}}`, nil, JenisKonfigurasi, 0, false},
		{"400", 400, `{"error":{"message":"image tidak valid"}}`, nil, JenisDitolak, 0, false},
		{"413", 413, `{"error":{"message":"terlalu besar"}}`, nil, JenisDitolak, 0, false},
		{"503 bukan JSON", 503, `bad gateway`, nil, JenisSementara, 0, false},
		// OpenRouter kadang menjawab 200 dengan galat di dalam body
		{"200 berisi galat 429", 200, `{"error":{"message":"provider rate limited","code":429}}`, nil, JenisBatas, 0, false},
		{"200 berisi galat tanpa kode", 200, `{"error":{"message":"provider error"}}`, nil, JenisSementara, 0, false},
		{"200 berisi galat kode teks", 200, `{"error":{"message":"x","code":"upstream"}}`, nil, JenisSementara, 0, false},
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
			_, err := groqUji(t, srv.URL, "qwen/qwen3.8-27b").Hasilkan(context.Background(), permintaanUji())
			g := galatDari(t, err)
			if g.Jenis != k.jenis || g.Tunggu != k.tunggu || g.HarianHabis != k.harian {
				t.Errorf("dapat jenis=%s tunggu=%v harian=%v, seharusnya jenis=%s tunggu=%v harian=%v",
					g.Jenis, g.Tunggu, g.HarianHabis, k.jenis, k.tunggu, k.harian)
			}
		})
	}
}

func TestKompatibelKunciTidakBocorDanTidakMengikutiRedirect(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, func(w http.ResponseWriter, req *http.Request) {
		jawab(401, `{"error":{"message":"bad key `+strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")+`"}}`)(w, req)
	})
	_, err := groqUji(t, srv.URL, "qwen/qwen3.8-27b").Hasilkan(context.Background(), permintaanUji())
	if strings.Contains(err.Error(), "RAHASIA") || !strings.Contains(err.Error(), "[kunci]") {
		t.Errorf("kunci harus ditutup di pesan galat: %v", err)
	}

	var tujuan, asal rekam
	srvTujuan := serverUji(t, &tujuan, jawab(200, pilihanSukses(`{"a":1}`, "stop")))
	srvAsal := serverUji(t, &asal, func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, srvTujuan.URL+"/curi", http.StatusTemporaryRedirect)
	})
	if _, err := groqUji(t, srvAsal.URL, "qwen/qwen3.8-27b").Hasilkan(context.Background(), permintaanUji()); err == nil || tujuan.jumlah != 0 {
		t.Errorf("redirect tidak boleh diikuti: tujuan menerima %d, galat %v", tujuan.jumlah, err)
	}
}

func TestKompatibelMampuDanPenolakanLangsung(t *testing.T) {
	var r rekam
	srv := serverUji(t, &r, jawab(200, pilihanSukses(`{"a":1}`, "stop")))
	k := groqUji(t, srv.URL, "qwen/qwen3.8-27b")

	for _, mime := range []string{MIMEJPEG, MIMEPNG, MIMEWEBP} {
		if !k.Mampu(mime, 1000) {
			t.Errorf("harus mampu membaca %s", mime)
		}
	}
	for nama, ok := range map[string]bool{
		"pdf":           k.Mampu(MIMEPDF, 1000),
		"heic":          k.Mampu(MIMEHEIC, 1000),
		"kosong":        k.Mampu(MIMEJPEG, 0),
		"terlalu besar": k.Mampu(MIMEJPEG, batasBerkasKompatibel+1),
	} {
		if ok {
			t.Errorf("%s seharusnya tidak didukung", nama)
		}
	}
	if !k.Mampu(MIMEJPEG, batasBerkasKompatibel) {
		t.Error("berkas tepat di batas harus diterima")
	}

	// Dipanggil langsung dengan PDF: ditolak tanpa mengirim apa pun
	p := permintaanUji()
	p.Berkas = &Berkas{MIME: MIMEPDF, Isi: []byte("%PDF-1.4")}
	_, err := k.Hasilkan(context.Background(), p)
	if g := galatDari(t, err); g.Jenis != JenisDitolak || r.jumlah != 0 {
		t.Errorf("PDF harus ditolak lokal tanpa permintaan jaringan: jenis %s, permintaan %d", g.Jenis, r.jumlah)
	}
}

func TestKompatibelValidasiKonstruktor(t *testing.T) {
	buruk := map[string]func() error{
		"kunci kosong":   func() error { _, e := BaruGroq("", "qwen/qwen3.8-27b"); return e },
		"model kosong":   func() error { _, e := BaruGroq(kunciGroqUji, ""); return e },
		"model berspasi": func() error { _, e := BaruOpenRouter(kunciORUji, "a b"); return e },
		"alamat http":    func() error { _, e := BaruGroq(kunciGroqUji, "m", OpsiHTTP{DasarURL: "http://evil.example"}); return e },
	}
	for nama, fn := range buruk {
		if fn() == nil {
			t.Errorf("%s: seharusnya ditolak", nama)
		}
	}
	k, _ := BaruGroq(kunciGroqUji, "qwen/qwen3.8-27b")
	if strings.Contains(k.String(), "RAHASIA") {
		t.Errorf("String() tidak boleh memuat kunci: %s", k.String())
	}
}
