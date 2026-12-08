// Paket konfigurasi memuat dan memvalidasi pengaturan worker dari environment.
//
// Semua masalah dikumpulkan lalu dilaporkan sekaligus, supaya pengguna tidak perlu
// memperbaiki satu variabel, menjalankan ulang, lalu menemukan masalah berikutnya.
// Pesan galat tidak pernah memuat nilai variabel, karena sebagian besar adalah rahasia.
package konfigurasi

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// PortBawaan dipakai bila PORT tidak diisi. Render mengisi PORT sendiri.
const PortBawaan = 8080

// Token worker wajib heksadesimal minimal 64 karakter, yaitu hasil openssl rand -hex 32.
// Format yang ketat sekaligus mencegah salah isi dengan kunci API penyedia lain.
var polaToken = regexp.MustCompile(`^[0-9a-fA-F]{64,}$`)

// Konfigurasi memuat pengaturan yang dibutuhkan worker. Field sengaja diekspor supaya
// verb %v pada fmt memanggil String() milik Rahasia pada setiap field rahasia.
type Konfigurasi struct {
	Port              int
	TokenWorker       Rahasia
	SupabaseURL       string
	SupabaseSecretKey Rahasia
	LLM               LLM
}

// Muat membaca konfigurasi lewat fungsi ambil, biasanya os.Getenv. Fungsi diberikan dari
// luar supaya pengujian tidak perlu mengubah environment proses.
func Muat(ambil func(string) string) (Konfigurasi, error) {
	var k Konfigurasi
	var masalah []string

	port, err := bacaPort(strings.TrimSpace(ambil("PORT")))
	if err != nil {
		masalah = append(masalah, err.Error())
	}
	k.Port = port

	token := strings.TrimSpace(ambil("WORKER_TOKEN"))
	switch {
	case token == "":
		masalah = append(masalah, "WORKER_TOKEN belum diisi. Buat dengan perintah: openssl rand -hex 32")
	case !polaToken.MatchString(token):
		masalah = append(masalah, "WORKER_TOKEN tidak valid. Isinya harus token acak heksadesimal minimal 64 karakter "+
			"dari perintah openssl rand -hex 32, bukan kunci API milik penyedia AI")
	}
	k.TokenWorker = Rahasia(token)

	alamat, err := validasiAlamatSupabase(strings.TrimSpace(ambil("SUPABASE_URL")))
	if err != nil {
		masalah = append(masalah, err.Error())
	}
	k.SupabaseURL = alamat

	kunci := strings.TrimSpace(ambil("SUPABASE_SECRET_KEY"))
	if err := validasiKunciSupabase(kunci); err != nil {
		masalah = append(masalah, err.Error())
	}
	k.SupabaseSecretKey = Rahasia(kunci)

	llm, masalahLLM := muatLLM(ambil)
	k.LLM = llm
	masalah = append(masalah, masalahLLM...)

	if len(masalah) > 0 {
		return Konfigurasi{}, laporkan(masalah)
	}
	return k, nil
}

func laporkan(masalah []string) error {
	var b strings.Builder
	b.WriteString("konfigurasi worker tidak valid:")
	for _, m := range masalah {
		b.WriteString("\n- ")
		b.WriteString(m)
	}
	return errors.New(b.String())
}

func bacaPort(teks string) (int, error) {
	if teks == "" {
		return PortBawaan, nil
	}
	port, err := strconv.Atoi(teks)
	if err != nil || port < 1 || port > 65535 {
		return PortBawaan, errors.New("PORT harus berupa angka antara 1 dan 65535")
	}
	return port, nil
}

// alamatLokal melaporkan apakah host adalah mesin lokal, satu-satunya tempat HTTP tanpa
// enkripsi diizinkan. Klien Supabase punya pengecekan sendiri yang sama (pertahanan berlapis).
func alamatLokal(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "[::1]"
}

func validasiAlamatSupabase(teks string) (string, error) {
	if teks == "" {
		return "", errors.New("SUPABASE_URL belum diisi. Nilainya sama dengan NEXT_PUBLIC_SUPABASE_URL di web/.env.local")
	}
	u, err := url.Parse(teks)
	if err != nil || u.Host == "" {
		return "", errors.New("SUPABASE_URL bukan alamat yang valid, contoh: https://abcdefgh.supabase.co")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("SUPABASE_URL hanya boleh berisi alamat dasar tanpa path, query, atau kredensial")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && alamatLokal(u.Hostname()):
	default:
		return "", errors.New("SUPABASE_URL harus memakai https (http hanya boleh untuk localhost)")
	}
	return u.Scheme + "://" + u.Host, nil
}

func validasiKunciSupabase(kunci string) error {
	if kunci == "" {
		return errors.New("SUPABASE_SECRET_KEY belum diisi. Nilainya sama dengan SUPABASE_SECRET_KEY di web/.env.local")
	}
	if strings.IndexFunc(kunci, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return errors.New("SUPABASE_SECRET_KEY mengandung spasi atau karakter kontrol, periksa apakah tersalin utuh")
	}
	if strings.HasPrefix(kunci, "sb_publishable_") {
		return errors.New("SUPABASE_SECRET_KEY berisi kunci publishable. Worker butuh kunci secret (sb_secret_...)")
	}
	if len(kunci) < 20 {
		return errors.New("SUPABASE_SECRET_KEY terlalu pendek untuk kunci yang valid")
	}
	return nil
}
