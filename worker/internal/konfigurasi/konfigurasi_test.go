package konfigurasi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	tokenSah  = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	kunciSah  = "sb_secret_abcdefghijklmnopqrstuvwxyz0123456789"
	alamatSah = "https://abcdefgh.supabase.co"
)

func dariPeta(m map[string]string) func(string) string {
	return func(nama string) string { return m[nama] }
}

func lengkap() map[string]string {
	return map[string]string{
		"WORKER_TOKEN":        tokenSah,
		"SUPABASE_URL":        alamatSah,
		"SUPABASE_SECRET_KEY": kunciSah,
	}
}

func TestMuatKonfigurasiLengkap(t *testing.T) {
	k, err := Muat(dariPeta(lengkap()))
	if err != nil {
		t.Fatalf("galat tidak terduga: %v", err)
	}
	if k.Port != PortBawaan {
		t.Errorf("port bawaan seharusnya %d, dapat %d", PortBawaan, k.Port)
	}
	if k.SupabaseURL != alamatSah {
		t.Errorf("alamat Supabase berubah: %q", k.SupabaseURL)
	}
	if k.TokenWorker.Nilai() != tokenSah || k.SupabaseSecretKey.Nilai() != kunciSah {
		t.Error("nilai rahasia asli harus tetap bisa diambil lewat Nilai()")
	}
}

func TestMuatPortKustom(t *testing.T) {
	env := lengkap()
	env["PORT"] = " 10000 "
	k, err := Muat(dariPeta(env))
	if err != nil || k.Port != 10000 {
		t.Fatalf("port 10000 seharusnya diterima, port=%d galat=%v", k.Port, err)
	}
}

func TestMuatPortTidakValid(t *testing.T) {
	for _, port := range []string{"abc", "0", "65536", "-1", "80.5"} {
		env := lengkap()
		env["PORT"] = port
		_, err := Muat(dariPeta(env))
		if err == nil || !strings.Contains(err.Error(), "PORT harus berupa angka") {
			t.Errorf("PORT=%q seharusnya ditolak karena alasan port, dapat: %v", port, err)
		}
	}
}

func TestMuatTokenDitolakDenganAlasanYangBenar(t *testing.T) {
	kasus := map[string]struct {
		nilai string
		pesan string
	}{
		"kosong":             {"", "WORKER_TOKEN belum diisi"},
		"hanya spasi":        {"   ", "WORKER_TOKEN belum diisi"},
		"terlalu pendek":     {"abcdef0123456789", "WORKER_TOKEN tidak valid"},
		"bukan heksadesimal": {strings.Repeat("g", 64), "WORKER_TOKEN tidak valid"},
		// Pola kunci API Google, kesalahan yang nyata pernah terjadi saat menyiapkan akun
		"mirip kunci Google": {"AIzaSyA-1234567890abcdefghijklmnopqrstuvw", "bukan kunci API milik penyedia AI"},
		"mengandung spasi":   {tokenSah[:32] + " " + tokenSah[32:], "WORKER_TOKEN tidak valid"},
	}
	for nama, k := range kasus {
		t.Run(nama, func(t *testing.T) {
			env := lengkap()
			env["WORKER_TOKEN"] = k.nilai
			_, err := Muat(dariPeta(env))
			if err == nil {
				t.Fatal("seharusnya ditolak")
			}
			if !strings.Contains(err.Error(), k.pesan) {
				t.Errorf("alasan penolakan salah, dapat: %v", err)
			}
			if k.nilai != "" && strings.TrimSpace(k.nilai) != "" && strings.Contains(err.Error(), k.nilai) {
				t.Error("pesan galat tidak boleh memuat nilai token")
			}
		})
	}
}

func TestMuatTokenHurufBesarDiterima(t *testing.T) {
	env := lengkap()
	env["WORKER_TOKEN"] = strings.ToUpper(tokenSah)
	if _, err := Muat(dariPeta(env)); err != nil {
		t.Fatalf("heksadesimal huruf besar seharusnya diterima: %v", err)
	}
}

func TestMuatAlamatSupabase(t *testing.T) {
	sah := map[string]string{
		"https://abcdefgh.supabase.co":  "https://abcdefgh.supabase.co",
		"https://abcdefgh.supabase.co/": "https://abcdefgh.supabase.co",
		"http://localhost:54321":        "http://localhost:54321",
		"http://127.0.0.1:54321":        "http://127.0.0.1:54321",
	}
	for masuk, harapan := range sah {
		env := lengkap()
		env["SUPABASE_URL"] = masuk
		k, err := Muat(dariPeta(env))
		if err != nil || k.SupabaseURL != harapan {
			t.Errorf("%q seharusnya menjadi %q, dapat %q galat=%v", masuk, harapan, k.SupabaseURL, err)
		}
	}

	tolak := map[string]string{
		"":                                        "belum diisi",
		"abcdefgh.supabase.co":                    "bukan alamat yang valid",
		"http://abcdefgh.supabase.co":             "harus memakai https",
		"ftp://abcdefgh.supabase.co":              "harus memakai https",
		"https://abcdefgh.supabase.co/rest/v1":    "tanpa path",
		"https://abcdefgh.supabase.co?x=1":        "tanpa path",
		"https://user:sandi@abcdefgh.supabase.co": "tanpa path, query, atau kredensial",
	}
	for masuk, pesan := range tolak {
		env := lengkap()
		env["SUPABASE_URL"] = masuk
		_, err := Muat(dariPeta(env))
		if err == nil || !strings.Contains(err.Error(), pesan) {
			t.Errorf("%q seharusnya ditolak dengan pesan %q, dapat: %v", masuk, pesan, err)
		}
	}
}

func TestMuatKunciSupabase(t *testing.T) {
	tolak := map[string]string{
		"":                                      "belum diisi",
		"sb_publishable_abcdefghijklmnopqr":     "kunci publishable",
		"sb_secret_pendek":                      "terlalu pendek",
		"sb_secret_abcdefghijkl mnopqrstuvwxyz": "spasi atau karakter kontrol",
	}
	for masuk, pesan := range tolak {
		env := lengkap()
		env["SUPABASE_SECRET_KEY"] = masuk
		_, err := Muat(dariPeta(env))
		if err == nil || !strings.Contains(err.Error(), pesan) {
			t.Errorf("kunci %q seharusnya ditolak dengan pesan %q, dapat: %v", masuk, pesan, err)
		}
	}
	// Kunci JWT lama (service_role) tetap diterima selama masa peralihan Supabase
	env := lengkap()
	env["SUPABASE_SECRET_KEY"] = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." + strings.Repeat("a", 40)
	if _, err := Muat(dariPeta(env)); err != nil {
		t.Errorf("kunci service_role lama seharusnya diterima: %v", err)
	}
}

func TestMuatMelaporkanSemuaMasalahSekaligus(t *testing.T) {
	_, err := Muat(dariPeta(map[string]string{"PORT": "x"}))
	if err == nil {
		t.Fatal("seharusnya gagal")
	}
	for _, kata := range []string{"PORT", "WORKER_TOKEN", "SUPABASE_URL", "SUPABASE_SECRET_KEY"} {
		if !strings.Contains(err.Error(), kata) {
			t.Errorf("laporan harus menyebut %s, dapat:\n%v", kata, err)
		}
	}
}

// Rahasia tidak boleh muncul lewat jalur pencetakan apa pun
func TestRahasiaTidakBocorKeLogDanFormat(t *testing.T) {
	k, err := Muat(dariPeta(lengkap()))
	if err != nil {
		t.Fatal(err)
	}

	cetakan := map[string]string{
		"%v":  fmt.Sprintf("%v", k),
		"%+v": fmt.Sprintf("%+v", k),
		"%#v": fmt.Sprintf("%#v", k),
		"%s":  fmt.Sprintf("%s", k.TokenWorker),
	}
	var jsonBuf []byte
	jsonBuf, err = json.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	cetakan["json"] = string(jsonBuf)

	var logBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("uji", "konfigurasi", k, "token", k.TokenWorker)
	cetakan["slog"] = logBuf.String()

	for jalur, hasil := range cetakan {
		if strings.Contains(hasil, tokenSah) || strings.Contains(hasil, kunciSah) {
			t.Errorf("rahasia bocor lewat %s: %s", jalur, hasil)
		}
	}
	if !strings.Contains(cetakan["%v"], "[disembunyikan]") {
		t.Errorf("cetakan harus menampilkan penutup, dapat: %s", cetakan["%v"])
	}
}

func tulisEnv(t *testing.T, isi string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(isi), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMuatBerkasEnv(t *testing.T) {
	isi := "\ufeff# komentar\n\nPORT=9000\nexport A=satu\nB=\"dua spasi\"\nC='tiga'\nD=nilai=dengan=sama\nE = longgar \nF=\n"
	hasil, err := MuatBerkasEnv(tulisEnv(t, isi))
	if err != nil {
		t.Fatal(err)
	}
	harapan := map[string]string{
		"PORT": "9000", "A": "satu", "B": "dua spasi", "C": "tiga",
		"D": "nilai=dengan=sama", "E": "longgar", "F": "",
	}
	if len(hasil) != len(harapan) {
		t.Errorf("jumlah variabel %d, seharusnya %d: %v", len(hasil), len(harapan), hasil)
	}
	for k, v := range harapan {
		if hasil[k] != v {
			t.Errorf("%s = %q, seharusnya %q", k, hasil[k], v)
		}
	}
}

func TestMuatBerkasEnvTidakAdaDianggapKosong(t *testing.T) {
	hasil, err := MuatBerkasEnv(filepath.Join(t.TempDir(), "tidak-ada.env"))
	if err != nil || len(hasil) != 0 {
		t.Fatalf("berkas yang tidak ada seharusnya kosong tanpa galat: %v %v", hasil, err)
	}
}

func TestMuatBerkasEnvBarisRusakTidakMembocorkanIsi(t *testing.T) {
	rahasia := "RAHASIA-SANGAT-PENTING"
	for nama, isi := range map[string]string{
		"tanpa tanda sama": "OKE=1\n" + rahasia + "\n",
		"nama tidak valid": "1NAMA=" + rahasia + "\n",
		"nama berspasi":    "NAMA BERSPASI=" + rahasia + "\n",
	} {
		_, err := MuatBerkasEnv(tulisEnv(t, isi))
		if err == nil {
			t.Errorf("%s: seharusnya galat", nama)
			continue
		}
		if strings.Contains(err.Error(), rahasia) {
			t.Errorf("%s: pesan galat membocorkan isi baris: %v", nama, err)
		}
		if !strings.Contains(err.Error(), "baris") {
			t.Errorf("%s: pesan harus menyebut nomor baris: %v", nama, err)
		}
	}
}

func TestMuatBerkasEnvTerlaluBesar(t *testing.T) {
	_, err := MuatBerkasEnv(tulisEnv(t, strings.Repeat("A=1\n", 20000)))
	if err == nil || !strings.Contains(err.Error(), "terlalu besar") {
		t.Fatalf("berkas besar seharusnya ditolak, dapat: %v", err)
	}
}

func TestTerapkanBerkasEnvTidakMenimpaVariabelYangAda(t *testing.T) {
	const sudahAda, baru = "UJI_WORKER_SUDAH_ADA", "UJI_WORKER_BARU"
	t.Setenv(sudahAda, "dari-shell")
	t.Cleanup(func() { os.Unsetenv(baru) })
	os.Unsetenv(baru)

	path := tulisEnv(t, sudahAda+"=dari-berkas\n"+baru+"=dari-berkas\n")
	if err := TerapkanBerkasEnv(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv(sudahAda); got != "dari-shell" {
		t.Errorf("variabel yang sudah ada tidak boleh ditimpa, dapat %q", got)
	}
	if got := os.Getenv(baru); got != "dari-berkas" {
		t.Errorf("variabel baru harus terisi dari berkas, dapat %q", got)
	}
}
