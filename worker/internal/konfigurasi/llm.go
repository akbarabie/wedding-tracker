package konfigurasi

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Nilai bawaan penyedia AI. Daftar model berubah cepat (Gemini mengganti generasi
// beberapa bulan sekali dan memetakan id lama ke yang baru), jadi semuanya bisa diganti
// lewat environment tanpa menyentuh kode.
//
// Gemini dua model karena kuota gratis dihitung per model. Model Lite dicoba lebih dulu:
// uji nyata menunjukkan hasilnya sama benarnya untuk nota, jawabannya sekitar 2 detik,
// dan jatah hariannya 25 kali lipat. Model Flash yang lebih besar menjadi cadangan saat
// Lite kena batas atau keluarannya tidak utuh, dan sempat menggantung di tingkat gratis.
// Model Gemma (misalnya gemma-4-31b-it) juga bisa ditambahkan lewat GEMINI_MODEL karena
// dilayani API yang sama dan kuota harian gratisnya jauh lebih besar.
const (
	ModelGroqBawaan       = "qwen/qwen3.8-27b"
	ModelOpenRouterBawaan = "openrouter/free"
)

// ModelGeminiBawaan dikembalikan lewat fungsi supaya pemanggil tidak bisa mengubah isi slice bersama.
func ModelGeminiBawaan() []string { return []string{"gemini-3.5-flash-lite", "gemini-3.8-flash"} }

// Nama penyedia yang dikenal, sekaligus kunci yang dipakai di LLM_URUTAN.
const (
	PenyediaGemini     = "gemini"
	PenyediaGroq       = "groq"
	PenyediaOpenRouter = "openrouter"
)

var (
	// Nama model Gemini masuk ke path URL, jadi dibatasi ketat
	polaModelGemini = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	// Groq dan OpenRouter memakai id berbentuk pembuat/model, kadang dengan akhiran :free
	polaModelUmum  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,99}$`)
	polaKunciBatas = regexp.MustCompile(`^(gemini|groq|openrouter)/[A-Za-z0-9][A-Za-z0-9._:/-]{0,99}$`)
)

// LLM berisi pengaturan semua penyedia AI. Penyedia tanpa kunci dianggap tidak aktif
// dan dilewati saat rantai disusun.
type LLM struct {
	Urutan []string
	// BatasHarian adalah jatah lokal per penyedia per hari, dengan kunci berbentuk
	// penyedia/model, misalnya gemini/gemini-3.8-flash. Kosong berarti tidak dibatasi.
	BatasHarian map[string]int
	Gemini      PengaturanGemini
	Groq        PengaturanKompatibel
	OpenRouter  PengaturanKompatibel
}

type PengaturanGemini struct {
	Kunci         Rahasia
	Model         []string
	LevelBerpikir string
}

type PengaturanKompatibel struct {
	Kunci Rahasia
	Model string
}

// Aktif mengembalikan nama penyedia yang punya kunci, sesuai urutan rantai.
func (l LLM) Aktif() []string {
	var hasil []string
	for _, nama := range l.Urutan {
		var ada bool
		switch nama {
		case PenyediaGemini:
			ada = l.Gemini.Kunci != ""
		case PenyediaGroq:
			ada = l.Groq.Kunci != ""
		case PenyediaOpenRouter:
			ada = l.OpenRouter.Kunci != ""
		}
		if ada {
			hasil = append(hasil, nama)
		}
	}
	return hasil
}

// awalanKunci memetakan awalan kunci yang dikenal ke pemiliknya. Dipakai mendeteksi kunci
// yang tertukar tempat, kesalahan yang nyata terjadi saat kunci Gemini sempat terisi di
// variabel lain. Pengecekan hanya menolak awalan milik penyedia LAIN dan tidak menuntut
// awalan tertentu, jadi perubahan format kunci di masa depan tidak ikut memblokir worker.
var awalanKunci = []struct{ awalan, pemilik string }{
	{"AIza", "Gemini"},
	{"gsk_", "Groq"},
	{"sk-or-", "OpenRouter"},
	{"sb_secret_", "Supabase"},
	{"sb_publishable_", "Supabase"},
}

func periksaKunciPenyedia(nama, variabel, kunci, pemilikSeharusnya string) error {
	if kunci == "" {
		return nil
	}
	if strings.IndexFunc(kunci, func(r rune) bool { return r <= ' ' || r == 0x7f }) >= 0 {
		return fmt.Errorf("%s mengandung spasi atau karakter kontrol, periksa apakah tersalin utuh", variabel)
	}
	if len(kunci) < 20 {
		return fmt.Errorf("%s terlalu pendek untuk kunci %s yang valid", variabel, nama)
	}
	for _, a := range awalanKunci {
		if strings.HasPrefix(kunci, a.awalan) && a.pemilik != pemilikSeharusnya {
			return fmt.Errorf("%s terlihat seperti kunci milik %s, bukan %s. Kunci tertukar tempat?", variabel, a.pemilik, nama)
		}
	}
	return nil
}

func muatLLM(ambil func(string) string) (LLM, []string) {
	var masalah []string
	tambah := func(err error) {
		if err != nil {
			masalah = append(masalah, err.Error())
		}
	}
	bersih := func(nama string) string { return strings.TrimSpace(ambil(nama)) }

	var l LLM

	urutan, err := bacaUrutan(bersih("LLM_URUTAN"))
	tambah(err)
	l.Urutan = urutan

	gKunci := bersih("GEMINI_API_KEY")
	tambah(periksaKunciPenyedia("Gemini", "GEMINI_API_KEY", gKunci, "Gemini"))
	l.Gemini.Kunci = Rahasia(gKunci)
	modelGemini, err := bacaDaftarModel("GEMINI_MODEL", bersih("GEMINI_MODEL"), ModelGeminiBawaan(), polaModelGemini)
	tambah(err)
	l.Gemini.Model = modelGemini
	level := strings.ToLower(bersih("GEMINI_LEVEL_BERPIKIR"))
	switch level {
	case "", "minimal", "low", "medium", "high":
		l.Gemini.LevelBerpikir = level
	default:
		tambah(fmt.Errorf("GEMINI_LEVEL_BERPIKIR harus salah satu dari minimal, low, medium, high, atau dikosongkan"))
	}

	rKunci := bersih("GROQ_API_KEY")
	tambah(periksaKunciPenyedia("Groq", "GROQ_API_KEY", rKunci, "Groq"))
	l.Groq.Kunci = Rahasia(rKunci)
	modelGroq, err := bacaModelTunggal("GROQ_MODEL", bersih("GROQ_MODEL"), ModelGroqBawaan)
	tambah(err)
	l.Groq.Model = modelGroq

	oKunci := bersih("OPENROUTER_API_KEY")
	tambah(periksaKunciPenyedia("OpenRouter", "OPENROUTER_API_KEY", oKunci, "OpenRouter"))
	l.OpenRouter.Kunci = Rahasia(oKunci)
	modelOR, err := bacaModelTunggal("OPENROUTER_MODEL", bersih("OPENROUTER_MODEL"), ModelOpenRouterBawaan)
	tambah(err)
	l.OpenRouter.Model = modelOR

	batas, err := bacaBatasHarian(bersih("LLM_BATAS_HARIAN"))
	tambah(err)
	l.BatasHarian = batas

	return l, masalah
}

// bacaBatasHarian membaca daftar berbentuk "penyedia/model=jumlah" dipisah koma. Angkanya
// diambil dari halaman kuota masing-masing penyedia, yang berbeda untuk tiap akun.
func bacaBatasHarian(teks string) (map[string]int, error) {
	hasil := map[string]int{}
	if teks == "" {
		return hasil, nil
	}
	for _, bagian := range strings.Split(teks, ",") {
		kunci, angka, ada := strings.Cut(strings.TrimSpace(bagian), "=")
		kunci = strings.TrimSpace(kunci)
		jumlah, err := strconv.Atoi(strings.TrimSpace(angka))
		if !ada || err != nil || jumlah < 1 || jumlah > 100000 || !polaKunciBatas.MatchString(kunci) {
			return map[string]int{}, fmt.Errorf("LLM_BATAS_HARIAN harus berbentuk penyedia/model=jumlah dipisah koma, contoh: gemini/gemini-3.8-flash=20")
		}
		hasil[kunci] = jumlah
	}
	return hasil, nil
}

func bacaUrutan(teks string) ([]string, error) {
	bawaan := []string{PenyediaGemini, PenyediaGroq, PenyediaOpenRouter}
	if teks == "" {
		return bawaan, nil
	}
	dikenal := map[string]bool{PenyediaGemini: true, PenyediaGroq: true, PenyediaOpenRouter: true}
	sudah := map[string]bool{}
	var hasil []string
	for _, bagian := range strings.Split(teks, ",") {
		nama := strings.ToLower(strings.TrimSpace(bagian))
		switch {
		case nama == "":
			return bawaan, fmt.Errorf("LLM_URUTAN memuat elemen kosong, contoh yang benar: gemini,groq,openrouter")
		case !dikenal[nama]:
			return bawaan, fmt.Errorf("LLM_URUTAN memuat penyedia yang tidak dikenal, pilihannya gemini, groq, dan openrouter")
		case sudah[nama]:
			return bawaan, fmt.Errorf("LLM_URUTAN memuat penyedia %s lebih dari sekali", nama)
		}
		sudah[nama] = true
		hasil = append(hasil, nama)
	}
	return hasil, nil
}

func bacaDaftarModel(variabel, teks string, bawaan []string, pola *regexp.Regexp) ([]string, error) {
	if teks == "" {
		return bawaan, nil
	}
	var hasil []string
	sudah := map[string]bool{}
	for _, bagian := range strings.Split(teks, ",") {
		nama := strings.TrimSpace(bagian)
		if !pola.MatchString(nama) {
			return bawaan, fmt.Errorf("%s memuat nama model yang tidak valid, pisahkan beberapa model dengan koma", variabel)
		}
		if sudah[nama] {
			continue
		}
		sudah[nama] = true
		hasil = append(hasil, nama)
	}
	if len(hasil) > 4 {
		return bawaan, fmt.Errorf("%s memuat lebih dari 4 model", variabel)
	}
	return hasil, nil
}

func bacaModelTunggal(variabel, teks, bawaan string) (string, error) {
	if teks == "" {
		return bawaan, nil
	}
	if !polaModelUmum.MatchString(teks) {
		return bawaan, fmt.Errorf("%s bukan nama model yang valid", variabel)
	}
	return teks, nil
}

// MuatLLM membaca hanya pengaturan penyedia AI, tanpa menuntut token worker dan Supabase.
// Dipakai alat pemeriksa kunci di lokal yang tidak butuh keduanya.
func MuatLLM(ambil func(string) string) (LLM, error) {
	l, masalah := muatLLM(ambil)
	if len(masalah) > 0 {
		return LLM{}, laporkan(masalah)
	}
	return l, nil
}
