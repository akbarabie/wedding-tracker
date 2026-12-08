package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	dasarGroq       = "https://api.groq.com/openai/v1"
	dasarOpenRouter = "https://openrouter.ai/api/v1"

	// Groq menerima gambar base64 sampai 4 MB. Base64 membengkak sepertiga, jadi berkas
	// mentah dibatasi di bawah 3 MB dengan sisa ruang untuk bagian JSON lainnya. Berkas
	// nota yang lebih besar dari itu otomatis dilewati dan dibaca penyedia lain.
	batasBerkasKompatibel = 2_800_000

	waktuGroq       = 30 * time.Second
	waktuOpenRouter = 60 * time.Second
)

// Kompatibel memanggil layanan dengan antarmuka chat completions ala OpenAI. Groq dan
// OpenRouter memakai bentuk permintaan yang sama dengan perbedaan kecil, yang ditampung
// di field ekstra dan nama parameter token. Hanya gambar JPEG, PNG, dan WEBP yang
// dijamin terbaca. PDF dan HEIC tidak, sehingga berkas seperti itu dilewati.
type Kompatibel struct {
	nama          string
	model         string
	kunci         string
	dasar         string
	http          *http.Client
	namaTokenMaks string
	tokenBawaan   int
	ekstra        map[string]any
}

func baruKompatibel(nama, model, kunci, dasarBawaan string, waktu time.Duration, namaTokenMaks string,
	tokenBawaan int, ekstra map[string]any, opsi []OpsiHTTP) (*Kompatibel, error) {

	if strings.TrimSpace(kunci) == "" {
		return nil, errors.New("llm: kunci " + nama + " kosong")
	}
	if model == "" || len(model) > 100 || strings.ContainsAny(model, " \t\r\n") {
		return nil, errors.New("llm: nama model " + nama + " tidak valid")
	}
	var o OpsiHTTP
	if len(opsi) > 0 {
		o = opsi[0]
	}
	dasar := dasarBawaan
	if o.DasarURL != "" {
		dasar = o.DasarURL
	}
	dasar, err := validasiDasar(dasar)
	if err != nil {
		return nil, err
	}
	return &Kompatibel{
		nama: nama, model: model, kunci: strings.TrimSpace(kunci), dasar: dasar,
		http: klienAman(o, waktu), namaTokenMaks: namaTokenMaks, tokenBawaan: tokenBawaan, ekstra: ekstra,
	}, nil
}

// BaruGroq membuat penyedia Groq. Untuk keluarga model qwen, mode berpikir dimatikan
// (reasoning_effort none) dan teks pemikiran disembunyikan (reasoning_format hidden).
// Tanpa itu, token berpikir menghabiskan batas token per menit yang kecil di tingkat
// gratis, dan Groq mewajibkan reasoning_format parsed atau hidden saat mode JSON dipakai.
func BaruGroq(kunci, model string, opsi ...OpsiHTTP) (*Kompatibel, error) {
	var ekstra map[string]any
	if strings.HasPrefix(model, "qwen/") {
		ekstra = map[string]any{"reasoning_effort": "none", "reasoning_format": "hidden"}
	}
	return baruKompatibel("groq", model, kunci, dasarGroq, waktuGroq, "max_completion_tokens", 1024, ekstra, opsi)
}

// BaruOpenRouter membuat penyedia OpenRouter. Model bawaan openrouter/free memilih satu
// model gratis yang mendukung gambar dan keluaran terstruktur, jadi daftar id model
// gratis yang cepat berganti tidak perlu dirawat di sini. Konsekuensinya, model yang
// menjawab bisa berbeda tiap permintaan.
func BaruOpenRouter(kunci, model string, opsi ...OpsiHTTP) (*Kompatibel, error) {
	return baruKompatibel("openrouter", model, kunci, dasarOpenRouter, waktuOpenRouter, "max_tokens", 4096, nil, opsi)
}

func (k *Kompatibel) Nama() string  { return k.nama }
func (k *Kompatibel) Model() string { return k.model }

// String mencegah kunci tercetak bila penyedia tidak sengaja dicatat.
func (k *Kompatibel) String() string { return "llm." + k.nama + "{" + k.model + "}" }

func (k *Kompatibel) Mampu(mime string, ukuran int) bool {
	switch mime {
	case MIMEJPEG, MIMEPNG, MIMEWEBP:
		return ukuran > 0 && ukuran <= batasBerkasKompatibel
	}
	return false
}

func (k *Kompatibel) Hasilkan(ctx context.Context, p Permintaan) (*Hasil, error) {
	mulai := time.Now()

	// Skema ikut ditulis di instruksi. Mode json_schema di sisi penyedia hanya berusaha
	// memenuhi skema (best effort): uji nyata menunjukkan Groq menjawab dengan nama field
	// yang berbeda dari skema. Dengan skema terlihat oleh model, kepatuhan naik, dan
	// pemanggil tetap wajib memvalidasi hasilnya.
	instruksi, err := instruksiDenganSkema(p)
	if err != nil {
		return nil, err
	}
	var konten any = instruksi
	if p.Berkas != nil {
		if !k.Mampu(p.Berkas.MIME, len(p.Berkas.Isi)) {
			return nil, &Galat{Penyedia: k.nama, Model: k.model, Jenis: JenisDitolak,
				Pesan: "jenis atau ukuran berkas tidak didukung penyedia ini"}
		}
		alamatData := "data:" + p.Berkas.MIME + ";base64," + base64.StdEncoding.EncodeToString(p.Berkas.Isi)
		konten = []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": alamatData}},
			map[string]any{"type": "text", "text": instruksi},
		}
	}

	maks := p.TokenKeluaranMaks
	if maks <= 0 {
		maks = k.tokenBawaan
	}
	body := map[string]any{
		"model":    k.model,
		"messages": []any{map[string]any{"role": "user", "content": konten}},
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": p.NamaSkema, "schema": p.Skema},
		},
		k.namaTokenMaks: maks,
	}
	for kunci, nilai := range k.ekstra {
		body[kunci] = nilai
	}

	jawab, err := kirimJSON(ctx, k.http, k.dasar+"/chat/completions",
		map[string]string{"Authorization": "Bearer " + k.kunci}, body, k.nama, k.model, k.kunci)
	if err != nil {
		return nil, err
	}
	if jawab.status < 200 || jawab.status >= 300 {
		return nil, k.galatDariJawaban(jawab.status, jawab)
	}
	return k.uraikan(jawab, mulai)
}

// instruksiDenganSkema menambahkan aturan keluaran dan skema JSON ke akhir instruksi.
func instruksiDenganSkema(p Permintaan) (string, error) {
	skema, err := json.Marshal(p.Skema)
	if err != nil {
		return "", fmt.Errorf("llm: gagal menyusun skema: %w", err)
	}
	return p.Instruksi + "\n\nJawab HANYA dengan satu objek JSON, tanpa teks lain dan tanpa pagar kode. " +
		"Pakai persis nama field pada skema berikut:\n" + string(skema), nil
}

type galatKompatibel struct {
	Message string          `json:"message"`
	Code    json.RawMessage `json:"code"`
}

type jawabKompatibel struct {
	Choices []struct {
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *galatKompatibel `json:"error"`
}

func (k *Kompatibel) uraikan(jawab *jawabanHTTP, mulai time.Time) (*Hasil, error) {
	buruk := func(pesan string) error {
		return &Galat{Penyedia: k.nama, Model: k.model, Jenis: JenisKeluaranBuruk, Status: jawab.status, Pesan: pesan}
	}
	var j jawabKompatibel
	if err := json.Unmarshal(jawab.isi, &j); err != nil {
		return nil, buruk("jawaban bukan JSON yang dikenali")
	}
	// OpenRouter kadang menjawab 200 dengan galat di dalam body saat penyedia di belakangnya gagal
	if j.Error != nil {
		status := http.StatusBadGateway
		if kode, err := strconv.Atoi(strings.Trim(string(j.Error.Code), `"`)); err == nil && kode >= 400 && kode <= 599 {
			status = kode
		}
		return nil, k.galatDariBody(status, j.Error.Message, jawab)
	}
	if len(j.Choices) == 0 {
		return nil, buruk("jawaban tanpa pilihan")
	}
	pilihan := j.Choices[0]
	// Berlaku juga bila teksnya kebetulan JSON utuh, dengan alasan yang sama seperti di Gemini
	if pilihan.FinishReason == "length" {
		return nil, buruk("keluaran terpotong karena batas token")
	}
	isi, err := ekstrakJSON(teksDariKonten(pilihan.Message.Content))
	if err != nil {
		return nil, buruk(err.Error())
	}
	return &Hasil{
		JSON: isi, Penyedia: k.nama, Model: k.model,
		TokenMasuk: j.Usage.PromptTokens, TokenKeluar: j.Usage.CompletionTokens,
		Durasi: time.Since(mulai),
	}, nil
}

// teksDariKonten menangani isi pesan yang berupa string biasa maupun daftar bagian teks.
func teksDariKonten(mentah json.RawMessage) string {
	var teks string
	if json.Unmarshal(mentah, &teks) == nil {
		return teks
	}
	var bagian []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(mentah, &bagian) == nil {
		var b strings.Builder
		for _, p := range bagian {
			if p.Type == "text" || p.Type == "" {
				b.WriteString(p.Text)
			}
		}
		return b.String()
	}
	return ""
}

func (k *Kompatibel) galatDariJawaban(status int, jawab *jawabanHTTP) error {
	var badan struct {
		Error *galatKompatibel `json:"error"`
	}
	_ = json.Unmarshal(jawab.isi, &badan)
	pesan := ""
	if badan.Error != nil {
		pesan = badan.Error.Message
	}
	return k.galatDariBody(status, pesan, jawab)
}

func (k *Kompatibel) galatDariBody(status int, pesan string, jawab *jawabanHTTP) error {
	galat := &Galat{
		Penyedia: k.nama, Model: k.model, Status: status,
		Jenis:  jenisDariStatus(status),
		Pesan:  bersihkanPesan(pesan, k.kunci),
		Tunggu: bacaRetryAfter(jawab.header.Get("Retry-After"), time.Now()),
	}
	if galat.Jenis == JenisBatas {
		// Pesan kuota harian berbeda antar layanan, misalnya "tokens per day (TPD)" di Groq
		// dan "free-models-per-day" di OpenRouter
		kecil := strings.ToLower(pesan)
		for _, tanda := range []string{"per day", "per-day", "(rpd)", "(tpd)", "daily"} {
			if strings.Contains(kecil, tanda) {
				galat.HarianHabis = true
				break
			}
		}
	}
	return galat
}
