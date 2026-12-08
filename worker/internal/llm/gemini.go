package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	dasarGemini = "https://generativelanguage.googleapis.com"
	// Batas inline Gemini adalah 20 MB per permintaan, dihitung setelah base64 (membengkak
	// sepertiga). Batas berkas mentah dibuat konservatif supaya tidak pernah mendekatinya.
	batasBerkasGemini = 15 << 20
	// Token keluaran Gemini mencakup token berpikir, jadi batasnya sengaja besar supaya
	// JSON tidak terpotong di tengah saat model berpikir panjang.
	tokenKeluaranGemini = 8192
	waktuGemini         = 30 * time.Second
)

var polaModelGeminiLLM = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Gemini memanggil API generateContent bawaan Google, bukan lapisan kompatibel OpenAI,
// karena hanya jalur bawaan yang membaca PDF dan HEIC secara langsung. Model Gemma
// (gemma-4-31b-it dan sejenisnya) dilayani endpoint yang sama dan memakai adaptor ini
// dengan kemampuan yang lebih sempit.
type Gemini struct {
	kunci         string
	model         string
	dasar         string
	levelBerpikir string
	http          *http.Client
}

// BaruGemini membuat penyedia untuk satu model. levelBerpikir boleh kosong (bawaan
// model) atau salah satu dari minimal, low, medium, high bila modelnya mendukung.
func BaruGemini(kunci, model, levelBerpikir string, opsi ...OpsiHTTP) (*Gemini, error) {
	if strings.TrimSpace(kunci) == "" {
		return nil, errors.New("llm: kunci Gemini kosong")
	}
	if !polaModelGeminiLLM.MatchString(model) {
		return nil, errors.New("llm: nama model Gemini tidak valid")
	}
	var o OpsiHTTP
	if len(opsi) > 0 {
		o = opsi[0]
	}
	dasar := dasarGemini
	if o.DasarURL != "" {
		dasar = o.DasarURL
	}
	dasar, err := validasiDasar(dasar)
	if err != nil {
		return nil, err
	}
	return &Gemini{
		kunci: strings.TrimSpace(kunci), model: model, dasar: dasar, levelBerpikir: levelBerpikir,
		http: klienAman(o, waktuGemini),
	}, nil
}

func (g *Gemini) Nama() string  { return "gemini" }
func (g *Gemini) Model() string { return g.model }

// String mencegah kunci tercetak bila penyedia tidak sengaja dicatat.
func (g *Gemini) String() string { return "llm.Gemini{" + g.model + "}" }

// adalahGemma membedakan model Gemma (keluarga model terbuka Google yang dilayani lewat API
// Gemini yang sama) dari model Gemini. Keduanya dipanggil dengan endpoint yang sama, tetapi
// kemampuannya berbeda.
func adalahGemma(model string) bool { return strings.HasPrefix(model, "gemma-") }

// Mampu: model Gemini membaca gambar JPEG, PNG, WEBP, HEIC, dan PDF. Model Gemma hanya
// dijamin membaca gambar JPEG, PNG, dan WEBP, jadi HEIC dan PDF diserahkan ke model lain.
func (g *Gemini) Mampu(mime string, ukuran int) bool {
	if ukuran <= 0 || ukuran > batasBerkasGemini {
		return false
	}
	switch mime {
	case MIMEJPEG, MIMEPNG, MIMEWEBP:
		return true
	case MIMEHEIC, MIMEPDF:
		return !adalahGemma(g.model)
	}
	return false
}

func (g *Gemini) Hasilkan(ctx context.Context, p Permintaan) (*Hasil, error) {
	mulai := time.Now()

	instruksi := p.Instruksi
	maks := p.TokenKeluaranMaks
	if maks <= 0 {
		maks = tokenKeluaranGemini
	}
	konfigGenerasi := map[string]any{"maxOutputTokens": maks}
	if adalahGemma(g.model) {
		// Dukungan mode JSON bawaan API untuk Gemma tidak dijamin sama dengan Gemini, dan
		// permintaan yang ditolak berarti satu model hilang dari rantai. Jalur yang pasti
		// jalan: skema disisipkan ke instruksi, lalu jawabannya diurai oleh ekstrakJSON
		// dan divalidasi pemanggil. Level berpikir tidak dikirim karena belum terverifikasi.
		skema, err := json.Marshal(p.Skema)
		if err != nil {
			return nil, fmt.Errorf("llm: gagal menyusun skema: %w", err)
		}
		instruksi += "\n\nJawab HANYA dengan satu objek JSON, tanpa teks lain dan tanpa pagar kode, " +
			"yang sesuai dengan skema JSON berikut:\n" + string(skema)
	} else {
		konfigGenerasi["responseMimeType"] = "application/json"
		konfigGenerasi["responseJsonSchema"] = p.Skema
		if g.levelBerpikir != "" {
			konfigGenerasi["thinkingConfig"] = map[string]any{"thinkingLevel": g.levelBerpikir}
		}
	}

	// Berkas ditaruh sebelum teks, urutan yang disarankan Google untuk masukan multimodal
	var bagian []any
	if p.Berkas != nil {
		bagian = append(bagian, map[string]any{"inlineData": map[string]any{
			"mimeType": p.Berkas.MIME,
			"data":     base64.StdEncoding.EncodeToString(p.Berkas.Isi),
		}})
	}
	bagian = append(bagian, map[string]any{"text": instruksi})

	body := map[string]any{
		"contents":         []any{map[string]any{"role": "user", "parts": bagian}},
		"generationConfig": konfigGenerasi,
	}

	alamat := g.dasar + "/v1beta/models/" + g.model + ":generateContent"
	jawab, err := kirimJSON(ctx, g.http, alamat, map[string]string{"x-goog-api-key": g.kunci},
		body, g.Nama(), g.model, g.kunci)
	if err != nil {
		return nil, err
	}
	if jawab.status < 200 || jawab.status >= 300 {
		return nil, g.galatDariJawaban(jawab)
	}
	return g.uraikan(jawab, mulai)
}

type jawabGemini struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text    string `json:"text"`
				Thought bool   `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
	} `json:"usageMetadata"`
}

func (g *Gemini) uraikan(jawab *jawabanHTTP, mulai time.Time) (*Hasil, error) {
	buruk := func(pesan string) error {
		return &Galat{Penyedia: g.Nama(), Model: g.model, Jenis: JenisKeluaranBuruk, Status: jawab.status, Pesan: pesan}
	}

	var j jawabGemini
	if err := json.Unmarshal(jawab.isi, &j); err != nil {
		return nil, buruk("jawaban bukan JSON yang dikenali")
	}
	if len(j.Candidates) == 0 {
		if j.PromptFeedback.BlockReason != "" {
			return nil, buruk("permintaan diblokir: " + bersihkanPesan(j.PromptFeedback.BlockReason, g.kunci))
		}
		return nil, buruk("jawaban tanpa kandidat")
	}
	kandidat := j.Candidates[0]
	// Selain STOP, keluaran tidak bisa dipercaya: MAX_TOKENS berarti terpotong, sisanya diblokir.
	// Aturan ini berlaku walau teksnya kebetulan JSON utuh, karena ekstraksi yang toleran bisa
	// saja mengambil potongan yang tampak sah dari keluaran yang sebenarnya tidak lengkap.
	if kandidat.FinishReason != "" && kandidat.FinishReason != "STOP" {
		return nil, buruk("model berhenti dengan alasan " + bersihkanPesan(kandidat.FinishReason, g.kunci))
	}

	// Bagian pemikiran model ditandai thought dan bukan bagian jawaban
	var teks strings.Builder
	for _, b := range kandidat.Content.Parts {
		if !b.Thought {
			teks.WriteString(b.Text)
		}
	}
	isi, err := ekstrakJSON(teks.String())
	if err != nil {
		return nil, buruk(err.Error())
	}
	return &Hasil{
		JSON: isi, Penyedia: g.Nama(), Model: g.model,
		TokenMasuk: j.UsageMetadata.PromptTokenCount, TokenKeluar: j.UsageMetadata.CandidatesTokenCount,
		Durasi: time.Since(mulai),
	}, nil
}

// galatDariJawaban menguraikan galat Google. Bentuknya:
// {"error":{"code","message","status","details":[{"@type","retryDelay"|"reason"|"violations"}]}}
func (g *Gemini) galatDariJawaban(jawab *jawabanHTTP) error {
	var badan struct {
		Error struct {
			Message string          `json:"message"`
			Status  string          `json:"status"`
			Details json.RawMessage `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(jawab.isi, &badan)

	var rincian []struct {
		RetryDelay string `json:"retryDelay"`
		Reason     string `json:"reason"`
		Violations []struct {
			QuotaID     string `json:"quotaId"`
			QuotaMetric string `json:"quotaMetric"`
		} `json:"violations"`
	}
	_ = json.Unmarshal(badan.Error.Details, &rincian)

	galat := &Galat{
		Penyedia: g.Nama(), Model: g.model, Status: jawab.status,
		Jenis: jenisDariStatus(jawab.status),
		Pesan: bersihkanPesan(badan.Error.Message, g.kunci),
	}
	galat.Tunggu = bacaRetryAfter(jawab.header.Get("Retry-After"), time.Now())
	for _, r := range rincian {
		if r.RetryDelay != "" {
			if d, err := time.ParseDuration(r.RetryDelay); err == nil && d > 0 {
				galat.Tunggu = jepit(d)
			}
		}
		// Kunci tidak valid dijawab Google dengan status 400, bukan 401, jadi dikoreksi di sini
		if r.Reason == "API_KEY_INVALID" {
			galat.Jenis = JenisKonfigurasi
		}
		for _, v := range r.Violations {
			if strings.Contains(v.QuotaID, "PerDay") || strings.Contains(v.QuotaMetric, "per_day") {
				galat.HarianHabis = true
			}
		}
	}
	if galat.Jenis == JenisDitolak && strings.Contains(strings.ToLower(badan.Error.Message), "api key not valid") {
		galat.Jenis = JenisKonfigurasi
	}
	if galat.Pesan == "" {
		galat.Pesan = bersihkanPesan(badan.Error.Status, g.kunci)
	}
	return galat
}
