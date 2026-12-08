package llm

import (
	"bytes"
	"testing"
)

// ftyp membuat awal berkas ISO base media dengan merek utama dan daftar merek kompatibel
func ftyp(utama string, kompatibel ...string) []byte {
	isi := []byte{0, 0, 0, 0x20, 'f', 't', 'y', 'p'}
	isi = append(isi, []byte(utama)...)
	isi = append(isi, 0, 0, 0, 0)
	for _, k := range kompatibel {
		isi = append(isi, []byte(k)...)
	}
	return append(isi, bytes.Repeat([]byte{0}, 64)...)
}

func TestDeteksiMIME(t *testing.T) {
	kasus := []struct {
		nama    string
		isi     []byte
		mime    string
		dikenal bool
	}{
		{"jpeg", []byte{0xff, 0xd8, 0xff, 0xe0, 0, 0x10}, MIMEJPEG, true},
		{"png", append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, 1, 2, 3), MIMEPNG, true},
		{"webp", []byte("RIFF\x24\x00\x00\x00WEBPVP8 "), MIMEWEBP, true},
		{"pdf", []byte("%PDF-1.7\n"), MIMEPDF, true},
		{"heic merek utama heic", ftyp("heic", "mif1"), MIMEHEIC, true},
		{"heic merek utama heix", ftyp("heix"), MIMEHEIC, true},
		{"heic lewat mif1 dengan kompatibel heic", ftyp("mif1", "heic"), MIMEHEIC, true},
		{"avif ditolak", ftyp("avif", "mif1", "miaf"), "", false},
		{"mif1 tanpa heic ditolak", ftyp("mif1", "miaf"), "", false},
		{"mp4 ditolak", ftyp("isom", "iso2", "mp41"), "", false},
		{"gif ditolak", []byte("GIF89a......"), "", false},
		{"riff bukan webp ditolak", []byte("RIFF\x24\x00\x00\x00WAVEfmt "), "", false},
		{"teks biasa", []byte("halo dunia"), "", false},
		{"kosong", nil, "", false},
		{"terlalu pendek", []byte{0xff, 0xd8}, "", false},
		{"ekstensi menipu: isi html", []byte("<html><body>nota.jpg</body></html>"), "", false},
	}
	for _, k := range kasus {
		mime, ok := DeteksiMIME(k.isi)
		if mime != k.mime || ok != k.dikenal {
			t.Errorf("%s: dapat (%q, %v), seharusnya (%q, %v)", k.nama, mime, ok, k.mime, k.dikenal)
		}
	}
}
