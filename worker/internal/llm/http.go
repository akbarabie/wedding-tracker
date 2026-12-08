package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OpsiHTTP bersifat opsional dan terutama dipakai pengujian untuk mengarahkan klien ke
// server palsu.
type OpsiHTTP struct {
	DasarURL string
	Klien    *http.Client
	Waktu    time.Duration
}

// Batas ukuran jawaban penyedia. Jawaban ekstraksi nota berupa JSON pendek, jadi
// 2 MB sudah sangat longgar dan melindungi memori dari jawaban raksasa.
const batasJawaban = 2 << 20

// Pengaman redirect: kunci ada di header, dan mengikuti redirect ke alamat lain berisiko
// membocorkannya.
func klienAman(o OpsiHTTP, waktuBawaan time.Duration) *http.Client {
	dasar := o.Klien
	if dasar == nil {
		waktu := o.Waktu
		if waktu <= 0 {
			waktu = waktuBawaan
		}
		dasar = &http.Client{Timeout: waktu}
	}
	salinan := *dasar
	salinan.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &salinan
}

// validasiDasar memastikan alamat dasar memakai HTTPS (HTTP hanya untuk mesin lokal, dipakai
// uji) dan membuang garis miring di akhir.
func validasiDasar(dasar string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(dasar))
	if err != nil || u.Host == "" {
		return "", errors.New("alamat dasar penyedia tidak valid")
	}
	host := u.Hostname()
	lokal := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && lokal) {
		return "", errors.New("alamat dasar penyedia harus memakai https")
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+u.Path, "/"), nil
}

// jawabanHTTP adalah hasil mentah satu permintaan.
type jawabanHTTP struct {
	status int
	header http.Header
	isi    []byte
}

// kirimJSON mengirim satu permintaan POST berisi JSON. Galat jaringan dan timeout
// dikembalikan sebagai *Galat bertipe sementara. Pembatalan konteks dari pemanggil
// dikembalikan apa adanya, bukan sebagai galat penyedia, supaya rantai berhenti dan tidak
// berpindah ke penyedia lain.
func kirimJSON(ctx context.Context, klien *http.Client, alamat string, header map[string]string,
	body any, nama, model, kunci string) (*jawabanHTTP, error) {

	isi, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("llm: gagal menyusun isi permintaan: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, alamat, bytes.NewReader(isi))
	if err != nil {
		return nil, fmt.Errorf("llm: gagal menyusun permintaan: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for k, v := range header {
		req.Header.Set(k, v)
	}

	resp, err := klien.Do(req)
	if err != nil {
		return nil, galatTransport(ctx, err, nama, model, kunci)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, batasJawaban+1))
	if err != nil {
		return nil, galatTransport(ctx, err, nama, model, kunci)
	}
	if len(data) > batasJawaban {
		return nil, &Galat{Penyedia: nama, Model: model, Jenis: JenisKeluaranBuruk, Status: resp.StatusCode,
			Pesan: "jawaban melebihi batas ukuran"}
	}
	return &jawabanHTTP{status: resp.StatusCode, header: resp.Header, isi: data}, nil
}

func galatTransport(ctx context.Context, err error, nama, model, kunci string) error {
	// Konteks dari pemanggil habis atau dibatalkan: itu keputusan pemanggil, bukan gangguan penyedia
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	// Pesan galat net/http memuat alamat lengkap permintaan, jadi hanya penyebab akarnya yang dipakai
	var galatURL *url.Error
	if errors.As(err, &galatURL) {
		err = galatURL.Err
	}
	return &Galat{Penyedia: nama, Model: model, Jenis: JenisSementara,
		Pesan: bersihkanPesan("permintaan gagal: "+err.Error(), kunci)}
}
