// Paket supabase adalah klien tipis untuk REST (PostgREST) dan Storage milik Supabase,
// ditulis hanya dengan standard library Go. Worker memakai kunci secret yang melewati RLS,
// jadi klien ini sengaja ketat: nama tabel dan path divalidasi, redirect tidak diikuti,
// ukuran respons dibatasi, dan kunci tidak pernah muncul di galat maupun hasil cetak.
package supabase

import (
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

const (
	// Waktu tunggu bawaan satu permintaan. Pemanggil bisa mempersempitnya lewat konteks.
	waktuBawaan = 30 * time.Second
	// Batas ukuran respons REST. Hasil kueri worker berupa beberapa baris pendek.
	batasRespons = 4 << 20
	// Potongan pesan galat dari server yang disimpan, supaya log tetap ringkas
	batasPesanGalat = 300
)

// Klien berbicara dengan satu proyek Supabase memakai satu kunci. Nilainya aman dipakai
// bersamaan oleh banyak goroutine.
type Klien struct {
	dasar string
	kunci string
	http  *http.Client
}

// Opsi bersifat opsional dan terutama dipakai pengujian.
type Opsi struct {
	HTTP *http.Client
}

// Baru membuat klien. Alamat harus HTTPS (HTTP hanya untuk mesin lokal) karena kunci
// secret dikirim di setiap permintaan.
func Baru(alamat, kunci string, opsi ...Opsi) (*Klien, error) {
	u, err := url.Parse(strings.TrimSpace(alamat))
	if err != nil || u.Host == "" {
		return nil, errors.New("alamat Supabase tidak valid")
	}
	lokal := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && lokal) {
		return nil, errors.New("alamat Supabase harus memakai https")
	}
	if strings.TrimSpace(kunci) == "" {
		return nil, errors.New("kunci Supabase kosong")
	}

	klienHTTP := &http.Client{Timeout: waktuBawaan}
	if len(opsi) > 0 && opsi[0].HTTP != nil {
		klienHTTP = opsi[0].HTTP
	}
	// Salinan supaya CheckRedirect tidak mengubah klien milik pemanggil
	salinan := *klienHTTP
	// Redirect tidak pernah diikuti. Kunci ada di header, dan Go meneruskan sebagian header
	// ke alamat lain pada redirect, jadi mengikutinya berisiko membocorkan kunci.
	salinan.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return &Klien{dasar: u.Scheme + "://" + u.Host, kunci: strings.TrimSpace(kunci), http: &salinan}, nil
}

// String dan GoString mencegah kunci ikut tercetak bila klien tidak sengaja dicatat.
func (k Klien) String() string   { return "supabase.Klien{" + k.dasar + "}" }
func (k Klien) GoString() string { return k.String() }

// GalatAPI adalah jawaban non-sukses dari Supabase. Hanya status, kode, dan pesan yang
// disimpan. Rincian (details, hint) dibuang karena bisa memuat nilai baris data pengguna.
type GalatAPI struct {
	Status int
	Kode   string
	Pesan  string
}

func (g *GalatAPI) Error() string {
	if g.Kode != "" {
		return fmt.Sprintf("supabase: status %d kode %s: %s", g.Status, g.Kode, g.Pesan)
	}
	return fmt.Sprintf("supabase: status %d: %s", g.Status, g.Pesan)
}

// TidakDitemukan melaporkan apakah galat berarti sumber dayanya tidak ada. Storage
// kadang menjawab HTTP 400 dengan statusCode 404 di dalam body, jadi keduanya dicek.
func (g *GalatAPI) TidakDitemukan() bool {
	return g.Status == http.StatusNotFound || g.Kode == "404" || g.Kode == "not_found"
}

// Kode galat Postgres yang berguna bagi pemanggil, misalnya 23505 untuk pelanggaran unik.
func (g *GalatAPI) KodePostgres() string { return g.Kode }

// pasangHeader menambahkan kredensial. Kunci baru (sb_secret_...) bukan JWT dan hanya
// boleh lewat header apikey: bila ikut dikirim sebagai Bearer, gateway Supabase mencoba
// menguraikannya sebagai JWT lalu menolak dengan "Invalid JWT". Kunci lama (JWT
// service_role) tetap dikirim di kedua header seperti yang dilakukan supabase-js.
func (k *Klien) pasangHeader(req *http.Request) {
	req.Header.Set("apikey", k.kunci)
	if !strings.HasPrefix(k.kunci, "sb_") {
		req.Header.Set("Authorization", "Bearer "+k.kunci)
	}
}

// kirim menjalankan permintaan dan menguraikan galat. Pada sukses, badan respons
// dikembalikan sebagai pembaca yang dibatasi ukurannya dan wajib ditutup pemanggil.
func (k *Klien) kirim(req *http.Request) (*http.Response, error) {
	k.pasangHeader(req)
	resp, err := k.http.Do(req)
	if err != nil {
		// Galat transport dibungkus tanpa menyertakan URL penuh dan header
		var galatURL *url.Error
		if errors.As(err, &galatURL) {
			return nil, fmt.Errorf("supabase: permintaan gagal: %w", galatURL.Err)
		}
		return nil, fmt.Errorf("supabase: permintaan gagal: %w", err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	return nil, uraikanGalat(resp)
}

func uraikanGalat(resp *http.Response) error {
	g := &GalatAPI{Status: resp.StatusCode}
	isi, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))

	// Bentuk galat PostgREST: {"code","message"}. Storage: {"statusCode","error","message"}.
	var badan struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		StatusCode any    `json:"statusCode"`
		Error      string `json:"error"`
	}
	if json.Unmarshal(isi, &badan) == nil && (badan.Message != "" || badan.Code != "" || badan.Error != "") {
		g.Pesan = badan.Message
		switch {
		case badan.Code != "":
			g.Kode = badan.Code
		case badan.StatusCode != nil:
			g.Kode = fmt.Sprint(badan.StatusCode)
		}
		if g.Kode == "" || g.Kode == "<nil>" {
			g.Kode = badan.Error
		}
		if g.Pesan == "" {
			g.Pesan = badan.Error
		}
	}
	if g.Pesan == "" {
		g.Pesan = "jawaban galat tidak dikenali"
	}
	if len(g.Pesan) > batasPesanGalat {
		g.Pesan = g.Pesan[:batasPesanGalat]
	}
	return g
}

// bacaJSON membaca badan respons sukses ke tujuan dengan batas ukuran. Tujuan nil berarti
// badan tidak dibutuhkan.
func bacaJSON(resp *http.Response, tujuan any) error {
	defer resp.Body.Close()
	if tujuan == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, batasRespons))
		return nil
	}
	isi, err := io.ReadAll(io.LimitReader(resp.Body, batasRespons+1))
	if err != nil {
		return fmt.Errorf("supabase: gagal membaca jawaban: %w", err)
	}
	if len(isi) > batasRespons {
		return errors.New("supabase: jawaban melebihi batas ukuran")
	}
	if len(isi) == 0 {
		return nil
	}
	if err := json.Unmarshal(isi, tujuan); err != nil {
		return errors.New("supabase: jawaban bukan JSON yang sesuai")
	}
	return nil
}

func (k *Klien) permintaan(ctx context.Context, metode, alamat string, body io.Reader) (*http.Request, error) {
	return http.NewRequestWithContext(ctx, metode, alamat, body)
}
