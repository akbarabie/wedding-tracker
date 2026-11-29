package konfigurasi

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

// Berkas .env hanya berisi beberapa baris pendek. Batas ini mencegah berkas keliru
// (misalnya biner) terbaca habis ke memori.
const batasBerkasEnv = 64 * 1024

var polaNamaVariabel = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// MuatBerkasEnv membaca berkas berformat NAMA=nilai. Berkas yang tidak ada dianggap kosong,
// karena di Render semua nilai datang dari environment dan tidak ada berkas .env.
//
// Aturan yang didukung sengaja sederhana: baris kosong dan komentar (diawali #) dilewati,
// awalan "export " boleh ada, dan nilai boleh diapit satu pasang tanda kutip. Komentar di
// akhir baris tidak didukung, karena tanda # bisa saja bagian dari nilai.
// Pesan galat hanya menyebut nomor baris, tidak pernah isi baris, karena isinya rahasia.
func MuatBerkasEnv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("gagal membuka %s: %w", path, err)
	}
	defer f.Close()

	if info, err := f.Stat(); err == nil && info.Size() > batasBerkasEnv {
		return nil, fmt.Errorf("%s terlalu besar untuk berkas .env", path)
	}

	hasil := map[string]string{}
	pemindai := bufio.NewScanner(io.LimitReader(f, batasBerkasEnv))
	nomor := 0
	for pemindai.Scan() {
		nomor++
		teks := pemindai.Text()
		if nomor == 1 {
			teks = strings.TrimPrefix(teks, "\ufeff")
		}
		teks = strings.TrimSpace(teks)
		if teks == "" || strings.HasPrefix(teks, "#") {
			continue
		}
		teks = strings.TrimPrefix(teks, "export ")

		nama, nilai, ada := strings.Cut(teks, "=")
		nama = strings.TrimSpace(nama)
		if !ada || !polaNamaVariabel.MatchString(nama) {
			return nil, fmt.Errorf("%s baris %d tidak berformat NAMA=nilai", path, nomor)
		}
		hasil[nama] = lepasKutip(strings.TrimSpace(nilai))
	}
	if err := pemindai.Err(); err != nil {
		return nil, fmt.Errorf("gagal membaca %s: %w", path, err)
	}
	return hasil, nil
}

func lepasKutip(nilai string) string {
	if len(nilai) >= 2 {
		awal, akhir := nilai[0], nilai[len(nilai)-1]
		if (awal == '"' || awal == '\'') && awal == akhir {
			return nilai[1 : len(nilai)-1]
		}
	}
	return nilai
}

// TerapkanBerkasEnv memasukkan isi berkas ke environment proses, tetapi tidak menimpa
// variabel yang sudah ada. Dengan begitu nilai dari shell atau dari Render selalu menang
// atas berkas .env yang tertinggal.
func TerapkanBerkasEnv(path string) error {
	nilai, err := MuatBerkasEnv(path)
	if err != nil {
		return err
	}
	for nama, isi := range nilai {
		if _, sudahAda := os.LookupEnv(nama); sudahAda {
			continue
		}
		if err := os.Setenv(nama, isi); err != nil {
			return fmt.Errorf("gagal mengatur variabel %s: %w", nama, err)
		}
	}
	return nil
}
