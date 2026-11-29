package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const tokenUji = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// penampung mencatat semua keluaran log supaya isinya bisa diperiksa
type penampung struct{ buf bytes.Buffer }

func (p *penampung) Write(b []byte) (int, error) { return p.buf.Write(b) }

func bangun(t *testing.T, o Opsi) (*httptest.Server, *penampung) {
	t.Helper()
	cat := &penampung{}
	o.Token = tokenUji
	o.Log = slog.New(slog.NewTextHandler(cat, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h, err := Baru(o)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, cat
}

func kirim(t *testing.T, metode, url string, header map[string]string, body io.Reader) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(metode, url, body)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	isi, _ := io.ReadAll(resp.Body)
	return resp, string(isi)
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func TestBaruMenolakTokenKosong(t *testing.T) {
	if _, err := Baru(Opsi{}); err == nil {
		t.Fatal("token kosong seharusnya ditolak")
	}
}

func TestHealthzTanpaToken(t *testing.T) {
	srv, _ := bangun(t, Opsi{})
	resp, isi := kirim(t, "GET", srv.URL+"/healthz", nil, nil)
	if resp.StatusCode != 200 || strings.TrimSpace(isi) != `{"status":"ok"}` {
		t.Fatalf("healthz: status %d isi %q", resp.StatusCode, isi)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("header aman tidak lengkap: %v", resp.Header)
	}
	if len(resp.Header.Get("X-Request-Id")) != 16 {
		t.Errorf("X-Request-Id seharusnya 16 karakter heksadesimal, dapat %q", resp.Header.Get("X-Request-Id"))
	}
	head, _ := kirim(t, "HEAD", srv.URL+"/healthz", nil, nil)
	if head.StatusCode != 200 {
		t.Errorf("HEAD /healthz seharusnya 200, dapat %d", head.StatusCode)
	}
}

func TestOtorisasiMenolakSemuaVarianTokenSalah(t *testing.T) {
	var dipanggil atomic.Int32
	srv, _ := bangun(t, Opsi{ProsesNota: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dipanggil.Add(1)
		w.WriteHeader(200)
	})})

	salah := map[string]map[string]string{
		"tanpa header":           nil,
		"header kosong":          {"Authorization": ""},
		"skema Basic":            {"Authorization": "Basic " + tokenUji},
		"tanpa skema":            {"Authorization": tokenUji},
		"Bearer tanpa nilai":     {"Authorization": "Bearer "},
		"token salah satu huruf": bearer(tokenUji[:63] + "0"),
		"token awalan saja":      bearer(tokenUji[:32]),
		"token ditambah akhiran": bearer(tokenUji + "x"),
		"token huruf besar":      bearer(strings.ToUpper(tokenUji)),
		"dua nilai":              {"Authorization": "Bearer " + tokenUji + " lain"},
	}
	var pesanPertama string
	for nama, header := range salah {
		resp, isi := kirim(t, "POST", srv.URL+"/worker/process-receipt", header, strings.NewReader("{}"))
		if resp.StatusCode != 401 {
			t.Errorf("%s: seharusnya 401, dapat %d", nama, resp.StatusCode)
		}
		if resp.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("%s: header WWW-Authenticate harus ada", nama)
		}
		// Semua penyebab dijawab sama persis supaya penyerang tidak bisa membedakannya
		if pesanPertama == "" {
			pesanPertama = isi
		} else if isi != pesanPertama {
			t.Errorf("%s: isi jawaban berbeda dari yang lain: %q vs %q", nama, isi, pesanPertama)
		}
	}
	if dipanggil.Load() != 0 {
		t.Fatalf("handler tidak boleh dijalankan tanpa token yang benar, dipanggil %d kali", dipanggil.Load())
	}
}

func TestOtorisasiMenerimaTokenBenar(t *testing.T) {
	var dipanggil atomic.Int32
	srv, _ := bangun(t, Opsi{ProsesNota: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dipanggil.Add(1)
		w.WriteHeader(202)
	})})
	for _, skema := range []string{"Bearer", "bearer", "BEARER"} {
		resp, _ := kirim(t, "POST", srv.URL+"/worker/process-receipt",
			map[string]string{"Authorization": skema + " " + tokenUji}, strings.NewReader("{}"))
		if resp.StatusCode != 202 {
			t.Errorf("skema %q dengan token benar seharusnya lolos, dapat %d", skema, resp.StatusCode)
		}
	}
	if dipanggil.Load() != 3 {
		t.Errorf("handler seharusnya dipanggil 3 kali, dapat %d", dipanggil.Load())
	}
}

func TestEndpointBelumDiimplementasikanMenjawab501(t *testing.T) {
	srv, _ := bangun(t, Opsi{})
	for _, path := range []string{"/worker/process-receipt", "/worker/check-reminders"} {
		resp, isi := kirim(t, "POST", srv.URL+path, bearer(tokenUji), strings.NewReader("{}"))
		if resp.StatusCode != 501 || !strings.Contains(isi, "belum diimplementasikan") {
			t.Errorf("%s: status %d isi %q", path, resp.StatusCode, isi)
		}
	}
}

func TestMetodeSalahDanPathAsingDitolak(t *testing.T) {
	var dipanggil atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { dipanggil.Add(1) })
	srv, _ := bangun(t, Opsi{ProsesNota: h, CekReminder: h})

	kasus := []struct{ metode, path string }{
		{"GET", "/worker/process-receipt"},
		{"PUT", "/worker/check-reminders"},
		{"POST", "/healthz"},
		{"GET", "/"},
		{"GET", "/worker"},
		{"POST", "/worker/process-receipt/"},
		{"POST", "/Worker/process-receipt"},
	}
	for _, k := range kasus {
		resp, isi := kirim(t, k.metode, srv.URL+k.path, bearer(tokenUji), nil)
		if resp.StatusCode != 404 || !strings.Contains(isi, "Tidak ditemukan") {
			t.Errorf("%s %s: seharusnya 404 JSON, dapat %d %q", k.metode, k.path, resp.StatusCode, isi)
		}
	}
	if dipanggil.Load() != 0 {
		t.Errorf("handler tidak boleh dipanggil, dipanggil %d kali", dipanggil.Load())
	}
}

func TestBatasBodyDitegakkanSetelahOtorisasi(t *testing.T) {
	var dipanggil atomic.Int32
	srv, _ := bangun(t, Opsi{ProsesNota: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		dipanggil.Add(1)
		w.WriteHeader(200)
	})})
	besar := strings.Repeat("a", int(BatasBodyBytes)+1)

	// Dengan token benar: ditolak 413 berdasarkan Content-Length, handler tidak jalan
	resp, _ := kirim(t, "POST", srv.URL+"/worker/process-receipt", bearer(tokenUji), strings.NewReader(besar))
	if resp.StatusCode != 413 {
		t.Errorf("body besar seharusnya 413, dapat %d", resp.StatusCode)
	}
	// Tanpa token: 401, bukan 413, jadi tidak ada informasi yang bocor ke pihak tanpa izin
	resp, _ = kirim(t, "POST", srv.URL+"/worker/process-receipt", nil, strings.NewReader(besar))
	if resp.StatusCode != 401 {
		t.Errorf("body besar tanpa token seharusnya 401, dapat %d", resp.StatusCode)
	}
	if dipanggil.Load() != 0 {
		t.Errorf("handler tidak boleh dipanggil, dipanggil %d kali", dipanggil.Load())
	}
}

func TestBatasBodyUntukBodyBertahapTanpaContentLength(t *testing.T) {
	var kode atomic.Int32
	srv, _ := bangun(t, Opsi{ProsesNota: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var isi map[string]any
		if !BacaJSON(w, r, &isi) {
			return
		}
		kode.Store(200)
		w.WriteHeader(200)
	})})

	// Body JSON valid tetapi melewati batas, dikirim tanpa Content-Length (chunked)
	jsonBesar := `{"x":"` + strings.Repeat("a", int(BatasBodyBytes)+10) + `"}`
	req, _ := http.NewRequest("POST", srv.URL+"/worker/process-receipt", io.NopCloser(strings.NewReader(jsonBesar)))
	req.Header.Set("Authorization", "Bearer "+tokenUji)
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = -1
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 413 || kode.Load() == 200 {
		t.Fatalf("body bertahap yang besar seharusnya 413 dan tidak lolos, dapat %d", resp.StatusCode)
	}
}

func TestBacaJSON(t *testing.T) {
	type isi struct {
		ReceiptID string `json:"receipt_id"`
	}
	srv, cat := bangun(t, Opsi{ProsesNota: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d isi
		if !BacaJSON(w, r, &d) {
			return
		}
		TulisJSON(w, 200, map[string]string{"diterima": d.ReceiptID})
	})})

	json := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + tokenUji}
	jsonUtf8 := map[string]string{"Content-Type": "application/json; charset=utf-8", "Authorization": "Bearer " + tokenUji}
	teks := map[string]string{"Content-Type": "text/plain", "Authorization": "Bearer " + tokenUji}
	tanpa := map[string]string{"Authorization": "Bearer " + tokenUji}

	kasus := []struct {
		nama   string
		header map[string]string
		body   string
		status int
		pesan  string
	}{
		{"valid", json, `{"receipt_id":"abc"}`, 200, `"diterima":"abc"`},
		{"valid dengan charset", jsonUtf8, `{"receipt_id":"abc"}  `, 200, `"diterima":"abc"`},
		{"content-type teks", teks, `{"receipt_id":"abc"}`, 415, "application/json"},
		{"tanpa content-type", tanpa, `{"receipt_id":"abc"}`, 415, "application/json"},
		{"field asing ditolak", json, `{"receipt_id":"abc","wedding_id":"lain"}`, 400, "bukan JSON yang valid"},
		{"JSON rusak", json, `{"receipt_id":`, 400, "bukan JSON yang valid"},
		{"tipe salah", json, `{"receipt_id":123}`, 400, "bukan JSON yang valid"},
		{"body kosong", json, ``, 400, "bukan JSON yang valid"},
		{"data tambahan", json, `{"receipt_id":"abc"}{"receipt_id":"x"}`, 400, "data tambahan"},
		{"sampah di belakang", json, `{"receipt_id":"abc"} sampah`, 400, "bukan JSON yang valid"},
	}
	for _, k := range kasus {
		resp, jawaban := kirim(t, "POST", srv.URL+"/worker/process-receipt", k.header, strings.NewReader(k.body))
		if resp.StatusCode != k.status || !strings.Contains(jawaban, k.pesan) {
			t.Errorf("%s: dapat %d %q, seharusnya %d memuat %q", k.nama, resp.StatusCode, jawaban, k.status, k.pesan)
		}
	}
	_ = cat
}

func TestBacaJSONTidakMembocorkanIsiPermintaanDiJawaban(t *testing.T) {
	srv, _ := bangun(t, Opsi{ProsesNota: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d struct{ A string }
		BacaJSON(w, r, &d)
	})})
	_, jawaban := kirim(t, "POST", srv.URL+"/worker/process-receipt",
		map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + tokenUji},
		strings.NewReader(`{"A": RAHASIA-DI-BODY}`))
	if strings.Contains(jawaban, "RAHASIA-DI-BODY") {
		t.Errorf("jawaban memantulkan isi permintaan: %q", jawaban)
	}
}

func TestPanicDipulihkanTanpaMembocorkanNilai(t *testing.T) {
	srv, cat := bangun(t, Opsi{ProsesNota: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("RAHASIA-DI-PANIC")
	})})

	resp, isi := kirim(t, "POST", srv.URL+"/worker/process-receipt", bearer(tokenUji), strings.NewReader("{}"))
	if resp.StatusCode != 500 || !strings.Contains(isi, "Terjadi kesalahan di server") {
		t.Fatalf("panic seharusnya menjadi 500 umum, dapat %d %q", resp.StatusCode, isi)
	}
	if strings.Contains(isi, "RAHASIA-DI-PANIC") || strings.Contains(cat.buf.String(), "RAHASIA-DI-PANIC") {
		t.Error("nilai panic tidak boleh muncul di jawaban maupun log")
	}
	if !strings.Contains(cat.buf.String(), "panic di handler") || !strings.Contains(cat.buf.String(), "jenis=string") {
		t.Errorf("log harus mencatat panic beserta jenisnya: %s", cat.buf.String())
	}
	if !strings.Contains(cat.buf.String(), "status=500") {
		t.Errorf("status 500 hasil panic harus tercatat di log permintaan: %s", cat.buf.String())
	}
	// Server tetap hidup setelah panic
	resp, _ = kirim(t, "GET", srv.URL+"/healthz", nil, nil)
	if resp.StatusCode != 200 {
		t.Errorf("server harus tetap melayani setelah panic, dapat %d", resp.StatusCode)
	}
}

func TestLogTidakMemuatRahasiaDanMengikutiIDPermintaan(t *testing.T) {
	srv, cat := bangun(t, Opsi{})

	resp, _ := kirim(t, "POST", srv.URL+"/worker/process-receipt?token=RAHASIA-DI-QUERY",
		map[string]string{"Authorization": "Bearer " + tokenUji, "X-Request-Id": "palsu level=ERROR"}, strings.NewReader("{}"))
	id := resp.Header.Get("X-Request-Id")
	kirim(t, "POST", srv.URL+"/worker/process-receipt",
		map[string]string{"Authorization": "Bearer TOKEN-SALAH-DI-LOG"}, strings.NewReader("{}"))
	kirim(t, "GET", srv.URL+"/healthz", nil, nil)

	log := cat.buf.String()
	for _, terlarang := range []string{tokenUji, "TOKEN-SALAH-DI-LOG", "RAHASIA-DI-QUERY", "palsu"} {
		if strings.Contains(log, terlarang) {
			t.Errorf("log tidak boleh memuat %q:\n%s", terlarang, log)
		}
	}
	if id == "" || !strings.Contains(log, "id="+id) {
		t.Errorf("log harus memuat id permintaan %q:\n%s", id, log)
	}
	if !strings.Contains(log, "level=WARN msg=\"otorisasi gagal\"") {
		t.Errorf("kegagalan otorisasi harus tercatat sebagai WARN:\n%s", log)
	}
	// Health check dicatat di tingkat DEBUG, permintaan lain di INFO
	for _, baris := range strings.Split(log, "\n") {
		switch {
		case strings.Contains(baris, "path=/healthz") && !strings.Contains(baris, "level=DEBUG"):
			t.Errorf("health check harus dicatat di tingkat DEBUG: %s", baris)
		case strings.Contains(baris, "path=/worker/process-receipt") &&
			strings.Contains(baris, "permintaan selesai") && !strings.Contains(baris, "level=INFO"):
			t.Errorf("permintaan biasa harus dicatat di tingkat INFO: %s", baris)
		}
	}
}

func TestJalankanBerhentiRapiSaatKonteksDibatalkan(t *testing.T) {
	h, _ := Baru(Opsi{Token: tokenUji})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, batal := context.WithCancel(context.Background())
	hasil := make(chan error, 1)
	go func() { hasil <- Jalankan(ctx, ln, h, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Second) }()

	resp, _ := kirim(t, "GET", "http://"+ln.Addr().String()+"/healthz", nil, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("server harus melayani sebelum dihentikan, dapat %d", resp.StatusCode)
	}
	batal()
	select {
	case err := <-hasil:
		if err != nil {
			t.Fatalf("berhenti rapi seharusnya tanpa galat, dapat %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Jalankan tidak kembali setelah konteks dibatalkan")
	}
	if c, err := net.DialTimeout("tcp", ln.Addr().String(), 200*time.Millisecond); err == nil {
		c.Close()
		t.Error("port seharusnya sudah tidak menerima koneksi")
	}
}

func TestJalankanMenungguPermintaanBerjalanSelesai(t *testing.T) {
	mulai := make(chan struct{})
	lepas := make(chan struct{})
	h, _ := Baru(Opsi{Token: tokenUji, ProsesNota: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(mulai)
		<-lepas
		TulisJSON(w, 200, map[string]string{"status": "selesai"})
	})})
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	ctx, batal := context.WithCancel(context.Background())
	hasil := make(chan error, 1)
	go func() { hasil <- Jalankan(ctx, ln, h, slog.New(slog.NewTextHandler(io.Discard, nil)), 3*time.Second) }()

	jawaban := make(chan string, 1)
	go func() {
		_, isi := kirim(t, "POST", "http://"+ln.Addr().String()+"/worker/process-receipt", bearer(tokenUji), strings.NewReader("{}"))
		jawaban <- isi
	}()
	<-mulai
	batal()

	select {
	case <-hasil:
		t.Fatal("Jalankan tidak boleh kembali selagi masih ada permintaan berjalan")
	case <-time.After(150 * time.Millisecond):
	}
	close(lepas)

	if isi := <-jawaban; !strings.Contains(isi, "selesai") {
		t.Errorf("permintaan yang sedang berjalan seharusnya selesai dengan utuh, dapat %q", isi)
	}
	if err := <-hasil; err != nil {
		t.Errorf("berhenti rapi seharusnya tanpa galat, dapat %v", err)
	}
}

func TestJalankanMelaporkanGalatBilaPermintaanTidakSelesaiTepatWaktu(t *testing.T) {
	mulai := make(chan struct{})
	lepas := make(chan struct{})
	t.Cleanup(func() { close(lepas) })
	h, _ := Baru(Opsi{Token: tokenUji, ProsesNota: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(mulai)
		<-lepas
	})})
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	ctx, batal := context.WithCancel(context.Background())
	hasil := make(chan error, 1)
	go func() {
		hasil <- Jalankan(ctx, ln, h, slog.New(slog.NewTextHandler(io.Discard, nil)), 100*time.Millisecond)
	}()

	go func() {
		req, _ := http.NewRequest("POST", "http://"+ln.Addr().String()+"/worker/process-receipt", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+tokenUji)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-mulai
	batal()

	select {
	case err := <-hasil:
		if err == nil || !strings.Contains(err.Error(), "tidak berhenti tuntas") {
			t.Fatalf("seharusnya galat batas waktu, dapat %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Jalankan harus kembali setelah batas waktu henti")
	}
}

func TestEncodingJSONGalatSesuaiBentukRouteNext(t *testing.T) {
	rec := httptest.NewRecorder()
	TulisGalat(rec, 418, "pesan uji")
	var isi map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &isi); err != nil || isi["galat"] != "pesan uji" || rec.Code != 418 {
		t.Fatalf("bentuk galat harus {\"galat\": ...}: %q %v", rec.Body.String(), err)
	}
}
