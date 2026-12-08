// Paket llm menyatukan beberapa penyedia AI vision di balik satu antarmuka, lalu
// merangkainya dengan perpindahan otomatis saat satu penyedia kena batas atau gangguan.
//
// Pemilihan penyedia sengaja berupa kode biasa yang deterministik, bukan agen AI: aturan
// "model ini untuk tugas itu, pindah ke yang lain bila 429" tidak butuh penalaran, dan
// menyerahkannya ke LLM menambah biaya token, latensi, serta permukaan serangan lewat
// isi foto yang tidak dipercaya.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Jenis berkas yang dikenal. Pengenalan jenis dari isi berkas dilakukan pemanggil.
const (
	MIMEJPEG = "image/jpeg"
	MIMEPNG  = "image/png"
	MIMEWEBP = "image/webp"
	MIMEHEIC = "image/heic"
	MIMEPDF  = "application/pdf"
)

// Berkas adalah satu gambar atau PDF yang dikirim ke model.
type Berkas struct {
	MIME string
	Isi  []byte
}

// Permintaan memuat satu tugas ekstraksi: instruksi, berkas opsional, dan skema JSON
// keluaran. Skema dibatasi pada himpunan bagian yang dipahami semua penyedia: object,
// properties, required, type, enum, dan description. Fitur lanjutan seperti $ref atau
// anyOf bisa ditolak salah satu penyedia.
type Permintaan struct {
	Instruksi         string
	Berkas            *Berkas
	NamaSkema         string
	Skema             map[string]any
	TokenKeluaranMaks int
	// Validasi bersifat opsional. Bila diisi, setiap jawaban penyedia diperiksa lebih dulu,
	// dan jawaban yang ditolak diperlakukan seperti keluaran rusak: rantai pindah ke
	// penyedia berikutnya. Dengan begitu satu "percobaan ulang" berarti model yang berbeda,
	// bukan mengulang model yang sama dengan hasil yang kemungkinan sama. Pesan galatnya
	// masuk log, jadi jangan menyertakan isi jawaban model di dalamnya.
	Validasi func(json []byte) error
}

func (p Permintaan) validasi() error {
	if strings.TrimSpace(p.Instruksi) == "" {
		return errors.New("llm: instruksi kosong")
	}
	if p.Skema == nil {
		return errors.New("llm: skema keluaran wajib diisi")
	}
	if p.NamaSkema == "" {
		return errors.New("llm: nama skema wajib diisi")
	}
	if p.Berkas != nil {
		if len(p.Berkas.Isi) == 0 {
			return errors.New("llm: berkas kosong")
		}
		switch p.Berkas.MIME {
		case MIMEJPEG, MIMEPNG, MIMEWEBP, MIMEHEIC, MIMEPDF:
		default:
			return errors.New("llm: jenis berkas tidak dikenal")
		}
	}
	return nil
}

// Hasil adalah keluaran sukses. JSON sudah dipastikan berupa satu objek JSON yang valid,
// tetapi isinya belum divalidasi terhadap skema. Itu tugas pemanggil, karena model bisa
// salah walaupun format keluarannya dipaksa.
type Hasil struct {
	JSON        []byte
	Penyedia    string
	Model       string
	TokenMasuk  int
	TokenKeluar int
	Durasi      time.Duration
}

// Penyedia adalah satu model di satu layanan. Satu layanan dengan dua model, misalnya
// dua model Gemini, didaftarkan sebagai dua Penyedia karena kuotanya terpisah per model.
type Penyedia interface {
	Nama() string
	Model() string
	// Mampu melaporkan apakah penyedia ini bisa membaca berkas berjenis mime dengan ukuran
	// byte tertentu. Dicek sebelum memanggil, supaya tidak ada permintaan yang pasti gagal.
	Mampu(mime string, ukuran int) bool
	Hasilkan(ctx context.Context, p Permintaan) (*Hasil, error)
}

// Kunci adalah identitas unik satu penyedia di rantai, dipakai untuk log dan pelacakan.
func Kunci(p Penyedia) string { return p.Nama() + "/" + p.Model() }

// Jenis mengelompokkan galat penyedia berdasarkan apa yang harus dilakukan rantai.
type Jenis int

const (
	// JenisBatas: kuota atau laju habis (429). Penyedia diistirahatkan sementara.
	JenisBatas Jenis = iota + 1
	// JenisSementara: gangguan di sisi penyedia atau jaringan (5xx, timeout).
	JenisSementara
	// JenisKonfigurasi: kunci salah, tidak berhak, atau model tidak ada (401, 403, 404).
	// Tidak akan sembuh sendiri, jadi diistirahatkan lama dan dicatat sebagai galat.
	JenisKonfigurasi
	// JenisDitolak: penyedia menolak isi permintaan (400, 413, 422).
	JenisDitolak
	// JenisKeluaranBuruk: penyedia menjawab, tetapi bukan JSON yang utuh (terpotong,
	// diblokir, atau rusak).
	JenisKeluaranBuruk
)

func (j Jenis) String() string {
	switch j {
	case JenisBatas:
		return "batas tercapai"
	case JenisSementara:
		return "gangguan sementara"
	case JenisKonfigurasi:
		return "konfigurasi bermasalah"
	case JenisDitolak:
		return "permintaan ditolak"
	case JenisKeluaranBuruk:
		return "keluaran tidak utuh"
	default:
		return "tidak dikenal"
	}
}

// Galat adalah kegagalan satu penyedia. Pesan sudah dibersihkan dari kunci dan dipotong.
type Galat struct {
	Penyedia string
	Model    string
	Jenis    Jenis
	Status   int
	// Tunggu adalah waktu tunggu yang diminta penyedia (Retry-After atau retryDelay)
	Tunggu time.Duration
	// HarianHabis menandai kuota harian yang habis, yang tidak pulih dalam hitungan detik
	HarianHabis bool
	Pesan       string
}

func (g *Galat) Error() string {
	teks := fmt.Sprintf("llm %s/%s: %s", g.Penyedia, g.Model, g.Jenis)
	if g.Status != 0 {
		teks += " (status " + strconv.Itoa(g.Status) + ")"
	}
	if g.Pesan != "" {
		teks += ": " + g.Pesan
	}
	return teks
}

const batasPesan = 200

// bersihkanPesan memotong pesan galat dan menghapus kunci bila ikut terpantul dari server,
// supaya pesan aman masuk log.
func bersihkanPesan(pesan, kunci string) string {
	pesan = strings.Join(strings.Fields(pesan), " ")
	if kunci != "" {
		pesan = strings.ReplaceAll(pesan, kunci, "[kunci]")
	}
	if len(pesan) > batasPesan {
		pesan = pesan[:batasPesan]
	}
	return pesan
}

// jenisDariStatus memetakan status HTTP umum ke jenis galat. Penyedia tertentu menambah
// aturan sendiri di atas ini, misalnya Gemini yang memakai 400 untuk kunci tidak valid.
func jenisDariStatus(status int) Jenis {
	switch {
	case status == http.StatusTooManyRequests:
		return JenisBatas
	case status == http.StatusUnauthorized, status == http.StatusForbidden,
		status == http.StatusNotFound, status == http.StatusPaymentRequired:
		return JenisKonfigurasi
	case status == http.StatusRequestTimeout, status >= 500:
		return JenisSementara
	default:
		return JenisDitolak
	}
}

const batasTungguMaks = time.Hour

// bacaRetryAfter membaca header Retry-After, yang berisi detik atau tanggal HTTP.
func bacaRetryAfter(nilai string, sekarang time.Time) time.Duration {
	nilai = strings.TrimSpace(nilai)
	if nilai == "" {
		return 0
	}
	if detik, err := strconv.ParseFloat(nilai, 64); err == nil {
		return jepit(time.Duration(detik * float64(time.Second)))
	}
	if t, err := http.ParseTime(nilai); err == nil {
		return jepit(t.Sub(sekarang))
	}
	return 0
}

// jepit membatasi waktu tunggu dari penyedia supaya header yang janggal tidak bisa
// mematikan satu penyedia berjam-jam.
func jepit(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	if d > batasTungguMaks {
		return batasTungguMaks
	}
	return d
}

// ekstrakJSON mengambil satu objek JSON dari teks jawaban model. Model yang dipaksa
// berkeluaran JSON biasanya patuh, tetapi sebagian (terutama model gratis yang dipilih
// acak oleh OpenRouter) masih membungkusnya dengan pagar kode markdown atau blok
// pemikiran. Hasilnya harus berupa objek, bukan array atau nilai tunggal.
func ekstrakJSON(teks string) ([]byte, error) {
	t := strings.TrimSpace(teks)
	// Buang blok pemikiran di awal bila ada
	if strings.HasPrefix(t, "<think>") {
		akhir := strings.Index(t, "</think>")
		if akhir < 0 {
			// Blok pemikiran tidak tertutup: keluaran terpotong saat model masih berpikir,
			// dan JSON di dalamnya adalah bagian dari pemikiran, bukan jawaban
			return nil, errors.New("jawaban terpotong di tengah blok pemikiran")
		}
		t = strings.TrimSpace(t[akhir+len("</think>"):])
	}
	// Buang pagar kode markdown
	if strings.HasPrefix(t, "```") {
		if baris := strings.Index(t, "\n"); baris >= 0 {
			t = t[baris+1:]
		}
		t = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(t), "```"))
	}
	if objekValid(t) {
		return []byte(t), nil
	}
	// Array ditolak seperti adanya. Mengambil objek di dalamnya akan menebak struktur yang tidak diminta.
	if strings.HasPrefix(t, "[") {
		return nil, errors.New("jawaban berupa array, bukan objek JSON")
	}
	// Terakhir, ambil dari kurung kurawal pertama sampai yang terakhir
	awal, akhir := strings.Index(t, "{"), strings.LastIndex(t, "}")
	if awal >= 0 && akhir > awal {
		if kandidat := t[awal : akhir+1]; objekValid(kandidat) {
			return []byte(kandidat), nil
		}
	}
	return nil, errors.New("jawaban bukan objek JSON yang valid")
}

func objekValid(t string) bool {
	if !json.Valid([]byte(t)) {
		return false
	}
	return bytes.HasPrefix(bytes.TrimSpace([]byte(t)), []byte("{"))
}
