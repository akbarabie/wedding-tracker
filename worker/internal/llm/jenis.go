package llm

import "bytes"

// DeteksiMIME menentukan jenis berkas dari isinya (magic bytes), bukan dari nama atau tipe
// yang dikirim klien, karena keduanya bisa dipalsukan. Hanya jenis yang didukung yang
// dikenali, sisanya mengembalikan false. AVIF sengaja tidak dikenali sebagai HEIC walaupun
// memakai wadah yang sama.
func DeteksiMIME(isi []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(isi, []byte{0xff, 0xd8, 0xff}):
		return MIMEJPEG, true
	case bytes.HasPrefix(isi, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return MIMEPNG, true
	case len(isi) >= 12 && bytes.HasPrefix(isi, []byte("RIFF")) && bytes.Equal(isi[8:12], []byte("WEBP")):
		return MIMEWEBP, true
	case bytes.HasPrefix(isi, []byte("%PDF-")):
		return MIMEPDF, true
	case adalahHEIC(isi):
		return MIMEHEIC, true
	}
	return "", false
}

// Merek utama keluarga HEIC pada kotak ftyp
var merekHEIC = [][]byte{
	[]byte("heic"), []byte("heix"), []byte("heim"), []byte("heis"),
	[]byte("hevc"), []byte("hevx"), []byte("hevm"), []byte("hevs"),
}

func adalahHEIC(isi []byte) bool {
	if len(isi) < 16 || !bytes.Equal(isi[4:8], []byte("ftyp")) {
		return false
	}
	utama := isi[8:12]
	for _, m := range merekHEIC {
		if bytes.Equal(utama, m) {
			return true
		}
	}
	// Merek umum HEIF (mif1, msf1) dianggap HEIC hanya bila merek kompatibelnya memuat
	// keluarga HEIC. Berkas AVIF memakai merek kompatibel avif dan tidak lolos di sini.
	if bytes.Equal(utama, []byte("mif1")) || bytes.Equal(utama, []byte("msf1")) {
		ujung := min(len(isi), 64)
		kompatibel := isi[16:ujung]
		for _, m := range merekHEIC {
			if bytes.Contains(kompatibel, m) {
				return true
			}
		}
	}
	return false
}
