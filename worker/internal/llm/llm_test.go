package llm

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

var skemaUji = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"adalah_nota": map[string]any{"type": "boolean"},
		"nominal":     map[string]any{"type": "integer"},
	},
	"required": []any{"adalah_nota"},
}

func permintaanUji() Permintaan {
	return Permintaan{
		Instruksi: "Ekstrak data nota ini.",
		Berkas:    &Berkas{MIME: MIMEJPEG, Isi: []byte{0xff, 0xd8, 0xff, 0xe0, 1, 2, 3}},
		NamaSkema: "nota",
		Skema:     skemaUji,
	}
}

func TestEkstrakJSON(t *testing.T) {
	sah := map[string]string{
		"objek polos":              `{"a":1}`,
		"dengan spasi dan baris":   "  \n{\"a\": 1}\n ",
		"pagar kode json":          "```json\n{\"a\":1}\n```",
		"pagar kode tanpa bahasa":  "```\n{\"a\":1}\n```",
		"blok pemikiran":           "<think>mari kita hitung {salah}</think>\n{\"a\":1}",
		"blok pemikiran dan pagar": "<think>x</think>\n```json\n{\"a\":1}\n```",
		"teks pengantar":           `Berikut hasilnya: {"a":1} semoga membantu`,
		"objek bersarang":          `{"a":{"b":[1,2,{"c":"}"}]}}`,
	}
	for nama, masuk := range sah {
		isi, err := ekstrakJSON(masuk)
		if err != nil || !strings.Contains(string(isi), `"a"`) {
			t.Errorf("%s: seharusnya berhasil, dapat %q %v", nama, isi, err)
		}
	}

	tolak := map[string]string{
		"kosong":              "",
		"hanya teks":          "maaf saya tidak bisa membaca gambar ini",
		"array":               `[{"a":1}]`,
		"angka":               `42`,
		"string JSON":         `"{\"a\":1}"`,
		"JSON terpotong":      `{"a":1, "b":`,
		"dua objek":           `{"a":1}{"b":2}`,
		"pemikiran tak tutup": `<think>{"a":1}`,
	}
	for nama, masuk := range tolak {
		if isi, err := ekstrakJSON(masuk); err == nil {
			t.Errorf("%s: seharusnya ditolak, dapat %q", nama, isi)
		}
	}
}

func TestBacaRetryAfter(t *testing.T) {
	sekarang := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	kasus := map[string]time.Duration{
		"":       0,
		"12":     12 * time.Second,
		"0.5":    500 * time.Millisecond,
		"  7 ":   7 * time.Second,
		"-5":     0,
		"abc":    0,
		"999999": time.Hour,
		sekarang.Add(90 * time.Second).UTC().Format(http.TimeFormat): 90 * time.Second,
		sekarang.Add(-time.Hour).UTC().Format(http.TimeFormat):       0,
	}
	for masuk, harapan := range kasus {
		if got := bacaRetryAfter(masuk, sekarang); got != harapan {
			t.Errorf("Retry-After %q: dapat %v, seharusnya %v", masuk, got, harapan)
		}
	}
}

func TestBersihkanPesan(t *testing.T) {
	if got := bersihkanPesan("kunci AIzaSECRET bocor\n\n di sini", "AIzaSECRET"); got != "kunci [kunci] bocor di sini" {
		t.Errorf("kunci harus ditutup dan spasi dirapikan: %q", got)
	}
	if got := bersihkanPesan(strings.Repeat("x", 500), ""); len(got) != batasPesan {
		t.Errorf("pesan harus dipotong ke %d, dapat %d", batasPesan, len(got))
	}
}

func TestJenisDariStatus(t *testing.T) {
	kasus := map[int]Jenis{
		429: JenisBatas, 401: JenisKonfigurasi, 402: JenisKonfigurasi, 403: JenisKonfigurasi, 404: JenisKonfigurasi,
		408: JenisSementara, 500: JenisSementara, 502: JenisSementara, 503: JenisSementara,
		400: JenisDitolak, 413: JenisDitolak, 422: JenisDitolak, 418: JenisDitolak,
	}
	for status, harapan := range kasus {
		if got := jenisDariStatus(status); got != harapan {
			t.Errorf("status %d: dapat %s, seharusnya %s", status, got, harapan)
		}
	}
}

func TestValidasiPermintaan(t *testing.T) {
	if err := permintaanUji().validasi(); err != nil {
		t.Fatalf("permintaan sah ditolak: %v", err)
	}
	buruk := map[string]func(*Permintaan){
		"instruksi kosong": func(p *Permintaan) { p.Instruksi = "  " },
		"tanpa skema":      func(p *Permintaan) { p.Skema = nil },
		"tanpa nama skema": func(p *Permintaan) { p.NamaSkema = "" },
		"berkas kosong":    func(p *Permintaan) { p.Berkas = &Berkas{MIME: MIMEJPEG} },
		"jenis asing":      func(p *Permintaan) { p.Berkas = &Berkas{MIME: "image/gif", Isi: []byte{1}} },
	}
	for nama, ubah := range buruk {
		p := permintaanUji()
		ubah(&p)
		if err := p.validasi(); err == nil {
			t.Errorf("%s: seharusnya ditolak", nama)
		}
	}
	tanpaBerkas := permintaanUji()
	tanpaBerkas.Berkas = nil
	if err := tanpaBerkas.validasi(); err != nil {
		t.Errorf("permintaan tanpa berkas harus sah: %v", err)
	}
}
