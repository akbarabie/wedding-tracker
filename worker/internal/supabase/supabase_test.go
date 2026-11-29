package supabase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	kunciBaru    = "sb_secret_RAHASIA_abcdefghijklmnopqrstuvwxyz"
	kunciLama    = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.RAHASIA_LAMA.tanda"
	idPernikahan = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	idBerkas     = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
)

// tangkapan menyimpan permintaan terakhir yang diterima server palsu
type tangkapan struct {
	metode string
	path   string // path mentah, sebelum decode
	query  url.Values
	header http.Header
	body   string
	jumlah atomic.Int32
}

func serverPalsu(t *testing.T, tangkap *tangkapan, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		isi, _ := io.ReadAll(r.Body)
		tangkap.metode = r.Method
		tangkap.path = r.URL.EscapedPath()
		tangkap.query = r.URL.Query()
		tangkap.header = r.Header.Clone()
		tangkap.body = string(isi)
		tangkap.jumlah.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func klienUji(t *testing.T, srv *httptest.Server, kunci string) *Klien {
	t.Helper()
	k, err := Baru(srv.URL, kunci)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func jawabJSON(status int, isi string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, isi)
	}
}

func TestBaruMenolakAlamatDanKunciTidakValid(t *testing.T) {
	tolak := map[string][2]string{
		"alamat kosong":    {"", kunciBaru},
		"tanpa skema":      {"abc.supabase.co", kunciBaru},
		"http bukan lokal": {"http://abc.supabase.co", kunciBaru},
		"skema asing":      {"ftp://abc.supabase.co", kunciBaru},
		"kunci kosong":     {"https://abc.supabase.co", "  "},
	}
	for nama, k := range tolak {
		if _, err := Baru(k[0], k[1]); err == nil {
			t.Errorf("%s: seharusnya ditolak", nama)
		}
	}
	for _, alamat := range []string{"https://abc.supabase.co", "http://localhost:54321", "http://127.0.0.1:54321"} {
		if _, err := Baru(alamat, kunciBaru); err != nil {
			t.Errorf("%s: seharusnya diterima: %v", alamat, err)
		}
	}
}

func TestKunciBaruHanyaLewatHeaderApikey(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(200, `[]`))
	if err := klienUji(t, srv, kunciBaru).Pilih(context.Background(), "receipts", nil, nil); err != nil {
		t.Fatal(err)
	}
	if tk.header.Get("apikey") != kunciBaru {
		t.Errorf("header apikey salah: %q", tk.header.Get("apikey"))
	}
	if _, ada := tk.header["Authorization"]; ada {
		t.Errorf("kunci sb_secret tidak boleh dikirim sebagai Bearer, dapat %q", tk.header.Get("Authorization"))
	}
}

func TestKunciLamaDikirimDiDuaHeader(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(200, `[]`))
	if err := klienUji(t, srv, kunciLama).Pilih(context.Background(), "receipts", nil, nil); err != nil {
		t.Fatal(err)
	}
	if tk.header.Get("apikey") != kunciLama || tk.header.Get("Authorization") != "Bearer "+kunciLama {
		t.Errorf("kunci JWT lama harus ada di apikey dan Authorization: %v", tk.header)
	}
}

func TestPilihMengirimQueryTerEscape(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(200, `[{"id":"1","status_proses":"menunggu"}]`))
	var baris []map[string]string
	q := url.Values{"select": {"*"}, "id": {"eq.a&b=c d+e"}}
	if err := klienUji(t, srv, kunciBaru).Pilih(context.Background(), "receipts", q, &baris); err != nil {
		t.Fatal(err)
	}
	if tk.metode != "GET" || tk.path != "/rest/v1/receipts" {
		t.Errorf("permintaan salah: %s %s", tk.metode, tk.path)
	}
	// Nilai berisi & dan = tetap satu parameter, tidak menyisipkan parameter baru
	if tk.query.Get("id") != "eq.a&b=c d+e" || tk.query.Has("b") {
		t.Errorf("nilai query tidak ter-escape dengan benar: %v", tk.query)
	}
	if len(baris) != 1 || baris[0]["status_proses"] != "menunggu" {
		t.Errorf("hasil salah: %v", baris)
	}
}

func TestSisipkanMemintaRepresentasiHanyaBilaHasilDiminta(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(201, `[{"id":"baru"}]`))
	k := klienUji(t, srv, kunciBaru)
	isi := map[string]any{"nominal": 150000, "deskripsi": "Fotokopi"}

	var hasil []map[string]string
	if err := k.Sisipkan(context.Background(), "expenses", isi, &hasil); err != nil {
		t.Fatal(err)
	}
	if tk.metode != "POST" || tk.header.Get("Prefer") != "return=representation" || len(hasil) != 1 {
		t.Errorf("sisip dengan hasil: %s Prefer=%q hasil=%v", tk.metode, tk.header.Get("Prefer"), hasil)
	}
	if tk.header.Get("Content-Type") != "application/json" || !strings.Contains(tk.body, `"nominal":150000`) {
		t.Errorf("isi permintaan salah: %q %q", tk.header.Get("Content-Type"), tk.body)
	}

	if err := k.Sisipkan(context.Background(), "expenses", isi, nil); err != nil {
		t.Fatal(err)
	}
	if tk.header.Get("Prefer") != "return=minimal" {
		t.Errorf("tanpa hasil seharusnya return=minimal, dapat %q", tk.header.Get("Prefer"))
	}
}

func TestPerbaruiUntukKlaimAtomik(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(200, `[{"id":"x"}]`))
	k := klienUji(t, srv, kunciBaru)

	var baris []map[string]string
	filter := url.Values{"id": {"eq.x"}, "status_proses": {"eq.menunggu"}}
	if err := k.Perbarui(context.Background(), "receipts", filter, map[string]string{"status_proses": "diproses"}, &baris); err != nil {
		t.Fatal(err)
	}
	if tk.metode != "PATCH" || tk.header.Get("Prefer") != "return=representation" || len(baris) != 1 {
		t.Errorf("klaim salah: %s Prefer=%q baris=%v", tk.metode, tk.header.Get("Prefer"), baris)
	}
	if tk.query.Get("status_proses") != "eq.menunggu" {
		t.Errorf("filter bersyarat tidak terkirim: %v", tk.query)
	}

	// Klaim yang kalah: server menjawab daftar kosong, dan itu harus terbaca sebagai nol baris
	srv2 := serverPalsu(t, &tk, jawabJSON(200, `[]`))
	var kosong []map[string]string
	if err := klienUji(t, srv2, kunciBaru).Perbarui(context.Background(), "receipts", filter, map[string]string{"a": "b"}, &kosong); err != nil {
		t.Fatal(err)
	}
	if len(kosong) != 0 {
		t.Errorf("klaim yang kalah seharusnya nol baris, dapat %v", kosong)
	}
}

func TestPerbaruiDanHapusTanpaFilterDitolakSebelumMengirim(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(200, `[]`))
	k := klienUji(t, srv, kunciBaru)
	if err := k.Perbarui(context.Background(), "receipts", nil, map[string]string{"a": "b"}, nil); err == nil || !strings.Contains(err.Error(), "tanpa filter") {
		t.Errorf("perbarui tanpa filter harus ditolak dengan alasan filter, dapat: %v", err)
	}
	if err := k.Hapus(context.Background(), "receipts", url.Values{}); err == nil || !strings.Contains(err.Error(), "tanpa filter") {
		t.Errorf("hapus tanpa filter harus ditolak dengan alasan filter, dapat: %v", err)
	}
	if tk.jumlah.Load() != 0 {
		t.Errorf("tidak boleh ada permintaan terkirim ke server, terkirim %d", tk.jumlah.Load())
	}
}

func TestHapusDanRpc(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			w.WriteHeader(204)
			return
		}
		jawabJSON(200, `{"sisa":29}`)(w, r)
	})
	k := klienUji(t, srv, kunciBaru)

	if err := k.Hapus(context.Background(), "receipts", url.Values{"id": {"eq.x"}}); err != nil {
		t.Fatal(err)
	}
	if tk.metode != "DELETE" || tk.header.Get("Prefer") != "return=minimal" {
		t.Errorf("hapus salah: %s %q", tk.metode, tk.header.Get("Prefer"))
	}

	var hasil map[string]int
	if err := k.Rpc(context.Background(), "pakai_kuota", map[string]string{"p_jenis": "unggah_nota"}, &hasil); err != nil {
		t.Fatal(err)
	}
	if tk.metode != "POST" || tk.path != "/rest/v1/rpc/pakai_kuota" || hasil["sisa"] != 29 {
		t.Errorf("rpc salah: %s %s %v", tk.metode, tk.path, hasil)
	}
	if err := k.Rpc(context.Background(), "tanpa_argumen", nil, nil); err != nil || tk.body != "{}" {
		t.Errorf("rpc tanpa argumen harus mengirim {}: %q %v", tk.body, err)
	}
}

func TestNamaTabelDanFungsiTidakValidDitolak(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(200, `[]`))
	k := klienUji(t, srv, kunciBaru)
	for _, nama := range []string{"", "Receipts", "receipts?select=*", "../auth/users", "a b", "receipts/ekstra", strings.Repeat("a", 64)} {
		if err := k.Pilih(context.Background(), nama, nil, nil); err == nil {
			t.Errorf("tabel %q seharusnya ditolak", nama)
		}
		if err := k.Rpc(context.Background(), nama, nil, nil); err == nil {
			t.Errorf("fungsi %q seharusnya ditolak", nama)
		}
	}
	if tk.jumlah.Load() != 0 {
		t.Errorf("tidak boleh ada permintaan terkirim, terkirim %d", tk.jumlah.Load())
	}
}

func TestGalatPostgRESTDiuraikanTanpaRincian(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(409,
		`{"code":"23505","message":"duplicate key value violates unique constraint","details":"Key (email)=(rahasia@contoh.id) already exists.","hint":"petunjuk"}`))
	err := klienUji(t, srv, kunciBaru).Sisipkan(context.Background(), "guests", map[string]string{"a": "b"}, nil)

	var g *GalatAPI
	if !errors.As(err, &g) {
		t.Fatalf("seharusnya *GalatAPI, dapat %T %v", err, err)
	}
	if g.Status != 409 || g.Kode != "23505" || !strings.Contains(g.Pesan, "duplicate key") {
		t.Errorf("galat salah diuraikan: %+v", g)
	}
	if strings.Contains(err.Error(), "rahasia@contoh.id") || strings.Contains(err.Error(), "petunjuk") {
		t.Errorf("rincian baris tidak boleh ikut di pesan galat: %v", err)
	}
	if g.TidakDitemukan() {
		t.Error("409 bukan tidak ditemukan")
	}
}

func TestGalatBentukStorageDanTidakDitemukan(t *testing.T) {
	var tk tangkapan
	// Storage pernah menjawab HTTP 400 dengan statusCode 404 di dalam body
	srv := serverPalsu(t, &tk, jawabJSON(400, `{"statusCode":"404","error":"not_found","message":"Object not found"}`))
	_, _, err := klienUji(t, srv, kunciBaru).UnduhObjek(context.Background(), "nota", idPernikahan+"/"+idBerkas+".jpg", 1024)
	var g *GalatAPI
	if !errors.As(err, &g) || !g.TidakDitemukan() || g.Pesan != "Object not found" {
		t.Fatalf("400 dengan statusCode 404 harus terbaca tidak ditemukan: %+v %v", g, err)
	}

	srv2 := serverPalsu(t, &tk, jawabJSON(404, `{}`))
	_, _, err = klienUji(t, srv2, kunciBaru).UnduhObjek(context.Background(), "nota", idPernikahan+"/"+idBerkas+".jpg", 1024)
	if !errors.As(err, &g) || !g.TidakDitemukan() {
		t.Fatalf("HTTP 404 harus terbaca tidak ditemukan: %v", err)
	}
}

func TestGalatBukanJSONDanKunciTidakBocor(t *testing.T) {
	var tk tangkapan
	// Gateway di depan Supabase bisa menjawab HTML. Isi yang memuat kunci pun tidak boleh bocor
	srv := serverPalsu(t, &tk, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		io.WriteString(w, "<html>Bad Gateway "+r.Header.Get("apikey")+"</html>")
	})
	k := klienUji(t, srv, kunciBaru)
	err := k.Pilih(context.Background(), "receipts", nil, nil)
	var g *GalatAPI
	if !errors.As(err, &g) || g.Status != 502 || g.Pesan != "jawaban galat tidak dikenali" {
		t.Fatalf("galat non-JSON salah diuraikan: %+v %v", g, err)
	}
	if strings.Contains(err.Error(), "RAHASIA") {
		t.Errorf("kunci bocor ke pesan galat: %v", err)
	}
}

func TestPesanGalatDipotong(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(500, `{"message":"`+strings.Repeat("x", 5000)+`"}`))
	err := klienUji(t, srv, kunciBaru).Pilih(context.Background(), "receipts", nil, nil)
	var g *GalatAPI
	if !errors.As(err, &g) || len(g.Pesan) != batasPesanGalat {
		t.Fatalf("pesan seharusnya dipotong ke %d, dapat %d", batasPesanGalat, len(g.Pesan))
	}
}

func TestKlienTidakMengikutiRedirect(t *testing.T) {
	var tujuan tangkapan
	srvTujuan := serverPalsu(t, &tujuan, jawabJSON(200, `[]`))
	var asal tangkapan
	srvAsal := serverPalsu(t, &asal, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srvTujuan.URL+"/curi", http.StatusTemporaryRedirect)
	})
	err := klienUji(t, srvAsal, kunciLama).Pilih(context.Background(), "receipts", nil, nil)
	var g *GalatAPI
	if !errors.As(err, &g) || g.Status != 307 {
		t.Errorf("redirect seharusnya dilaporkan sebagai galat 307, dapat %v", err)
	}
	if tujuan.jumlah.Load() != 0 {
		t.Errorf("alamat tujuan redirect tidak boleh menerima permintaan (kunci bisa bocor), menerima %d", tujuan.jumlah.Load())
	}
}

func TestJawabanREST_Terlalu_Besar(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `["`)
		io.WriteString(w, strings.Repeat("a", batasRespons+10))
		io.WriteString(w, `"]`)
	})
	var hasil []string
	err := klienUji(t, srv, kunciBaru).Pilih(context.Background(), "receipts", nil, &hasil)
	if err == nil || !strings.Contains(err.Error(), "melebihi batas ukuran") {
		t.Fatalf("jawaban raksasa harus ditolak karena ukuran, dapat: %v", err)
	}
}

func TestJawabanBukanJSONYangSesuai(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(200, `{"bukan":"daftar"}`))
	var hasil []string
	err := klienUji(t, srv, kunciBaru).Pilih(context.Background(), "receipts", nil, &hasil)
	if err == nil || !strings.Contains(err.Error(), "bukan JSON yang sesuai") {
		t.Fatalf("bentuk jawaban yang salah harus dilaporkan, dapat: %v", err)
	}
}

func TestUnduhObjekBerhasil(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte{0xff, 0xd8, 0xff, 0xe0, 1, 2, 3})
	})
	isi, jenis, err := klienUji(t, srv, kunciBaru).UnduhObjek(context.Background(), "nota", idPernikahan+"/"+idBerkas+".jpg", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if len(isi) != 7 || jenis != "image/jpeg" {
		t.Errorf("hasil unduh salah: %d byte, jenis %q", len(isi), jenis)
	}
	if tk.metode != "GET" || tk.path != "/storage/v1/object/nota/"+idPernikahan+"/"+idBerkas+".jpg" {
		t.Errorf("alamat unduh salah: %s %s", tk.metode, tk.path)
	}
}

func TestUnduhObjekMenolakBerkasTerlaluBesar(t *testing.T) {
	for nama, kirimBertahap := range map[string]bool{"dengan Content-Length": false, "tanpa Content-Length (bertahap)": true} {
		t.Run(nama, func(t *testing.T) {
			var tk tangkapan
			srv := serverPalsu(t, &tk, func(w http.ResponseWriter, _ *http.Request) {
				data := []byte(strings.Repeat("x", 2048))
				if kirimBertahap {
					w.(http.Flusher).Flush() // memaksa chunked, tanpa Content-Length
				}
				w.Write(data)
			})
			_, _, err := klienUji(t, srv, kunciBaru).UnduhObjek(context.Background(), "nota", idPernikahan+"/"+idBerkas+".pdf", 1024)
			if !errors.Is(err, ErrObjekTerlaluBesar) {
				t.Fatalf("seharusnya ErrObjekTerlaluBesar, dapat: %v", err)
			}
		})
	}

	// Tepat di batas tetap diterima
	var tk tangkapan
	srv := serverPalsu(t, &tk, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(strings.Repeat("x", 1024))) })
	isi, _, err := klienUji(t, srv, kunciBaru).UnduhObjek(context.Background(), "nota", idPernikahan+"/"+idBerkas+".pdf", 1024)
	if err != nil || len(isi) != 1024 {
		t.Errorf("berkas tepat di batas seharusnya diterima: %d byte, galat %v", len(isi), err)
	}
}

func TestPathDanBucketBerbahayaDitolakSebelumMengirim(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(200, `ok`))
	k := klienUji(t, srv, kunciBaru)

	pathBuruk := []string{
		"", "/awal-garis-miring.jpg", "folder//ganda.jpg", "../rahasia/berkas.jpg", "folder/../../luar.jpg",
		"folder/./berkas.jpg", "folder\\berkas.jpg", "folder/berkas.jpg?x=1", "folder/berkas%2e%2e.jpg",
		"folder/ber kas.jpg", "folder/berkas.jpg#frag", "folder/\x00berkas.jpg", "folder/" + strings.Repeat("a", 600),
		"folder/akhir-garis-miring/",
	}
	for _, p := range pathBuruk {
		if _, _, err := k.UnduhObjek(context.Background(), "nota", p, 1024); err == nil {
			t.Errorf("path %q seharusnya ditolak", p)
		}
		if err := k.HapusObjek(context.Background(), "nota", p); err == nil {
			t.Errorf("path hapus %q seharusnya ditolak", p)
		}
	}
	for _, b := range []string{"", "Nota", "../nota", "nota/../x", "nota?x", "-awal", strings.Repeat("a", 64)} {
		if _, _, err := k.UnduhObjek(context.Background(), b, "a/b.jpg", 1024); err == nil {
			t.Errorf("bucket %q seharusnya ditolak", b)
		}
		if err := k.HapusObjek(context.Background(), b, "a/b.jpg"); err == nil {
			t.Errorf("bucket hapus %q seharusnya ditolak", b)
		}
	}
	if _, _, err := k.UnduhObjek(context.Background(), "nota", "a/b.jpg", 0); err == nil {
		t.Error("batas ukuran nol seharusnya ditolak")
	}
	if tk.jumlah.Load() != 0 {
		t.Errorf("tidak boleh ada permintaan terkirim, terkirim %d", tk.jumlah.Load())
	}
}

func TestHapusObjekMengirimDaftarPrefixes(t *testing.T) {
	var tk tangkapan
	srv := serverPalsu(t, &tk, jawabJSON(200, `[{"name":"x"}]`))
	k := klienUji(t, srv, kunciBaru)
	p1, p2 := idPernikahan+"/"+idBerkas+".jpg", idPernikahan+"/cccccccc-cccc-cccc-cccc-cccccccccccc.pdf"
	if err := k.HapusObjek(context.Background(), "nota", p1, p2); err != nil {
		t.Fatal(err)
	}
	if tk.metode != "DELETE" || tk.path != "/storage/v1/object/nota" {
		t.Errorf("permintaan hapus salah: %s %s", tk.metode, tk.path)
	}
	if tk.body != `{"prefixes":["`+p1+`","`+p2+`"]}` {
		t.Errorf("isi permintaan hapus salah: %s", tk.body)
	}
	if err := k.HapusObjek(context.Background(), "nota"); err == nil {
		t.Error("hapus tanpa path seharusnya ditolak")
	}
}

func TestKonteksDibatalkanMenghentikanPermintaan(t *testing.T) {
	var tk tangkapan
	lepas := make(chan struct{})
	srv := serverPalsu(t, &tk, func(w http.ResponseWriter, _ *http.Request) { <-lepas })
	// Didaftarkan setelah serverPalsu: cleanup berjalan terbalik, jadi handler dilepas lebih
	// dulu sebelum srv.Close() menunggu semua permintaan selesai. Urutan sebaliknya deadlock.
	t.Cleanup(func() { close(lepas) })

	ctx, batal := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer batal()
	mulai := time.Now()
	err := klienUji(t, srv, kunciBaru).Pilih(ctx, "receipts", nil, nil)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("seharusnya galat batas waktu konteks, dapat: %v", err)
	}
	if time.Since(mulai) > 2*time.Second {
		t.Error("permintaan harus berhenti segera setelah konteks habis")
	}
}

func TestGalatTransportTidakMemuatAlamatAtauKunci(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	alamat := srv.URL
	srv.Close() // port ditutup, sambungan pasti gagal
	k, _ := Baru(alamat, kunciBaru)
	err := k.Pilih(context.Background(), "receipts", url.Values{"id": {"eq.rahasia"}}, nil)
	if err == nil {
		t.Fatal("seharusnya gagal tersambung")
	}
	for _, terlarang := range []string{alamat, "RAHASIA", "eq.rahasia", "/rest/v1"} {
		if strings.Contains(err.Error(), terlarang) {
			t.Errorf("galat transport memuat %q: %v", terlarang, err)
		}
	}
}

func TestKunciTidakBocorLewatPencetakan(t *testing.T) {
	k, _ := Baru("https://abc.supabase.co", kunciBaru)
	for nama, cetak := range map[string]string{
		"%v":  fmt.Sprintf("%v", k),
		"%+v": fmt.Sprintf("%+v", *k),
		"%#v": fmt.Sprintf("%#v", k),
		"%s":  fmt.Sprintf("%s", *k),
	} {
		if strings.Contains(cetak, "RAHASIA") {
			t.Errorf("kunci bocor lewat %s: %s", nama, cetak)
		}
	}
}
