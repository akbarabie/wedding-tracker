package nota

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/akbarabie/wedding-tracker/worker/internal/llm"
	"github.com/akbarabie/wedding-tracker/worker/internal/server"
)

const tokenUji = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// serverLengkap memasang handler di server worker sungguhan, lengkap dengan otorisasi
// token, batas body, dan pemulihan panic.
func serverLengkap(t *testing.T, p *Pemroses) *httptest.Server {
	t.Helper()
	h, err := server.Baru(server.Opsi{Token: tokenUji, ProsesNota: &Handler{P: p, Log: p.Log}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func kirimProses(t *testing.T, srv *httptest.Server, token, tipe, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", srv.URL+"/worker/process-receipt", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if tipe != "" {
		req.Header.Set("Content-Type", tipe)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	isi, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(isi)
}

func jsonID(id string) string { return `{"receipt_id":"` + id + `"}` }

func TestEndpointMenolakPermintaanTidakSah(t *testing.T) {
	ai := &palsuAI{nama: "a", jawaban: []func(context.Context) (*llm.Hasil, error){balasJSON("a", notaBagus)}}
	u := bangunUji(t, ai)
	u.db.notaStandar()
	srv := serverLengkap(t, u.pemroses)

	kasus := []struct {
		nama, token, tipe, body string
		status                  int
		pesan                   string
	}{
		{"tanpa token", "", "application/json", jsonID(idNota), 401, "Tidak berwenang"},
		{"token salah", "salah", "application/json", jsonID(idNota), 401, "Tidak berwenang"},
		{"content-type teks", tokenUji, "text/plain", jsonID(idNota), 415, "application/json"},
		{"tanpa content-type", tokenUji, "", jsonID(idNota), 415, "application/json"},
		{"JSON rusak", tokenUji, "application/json", `{"receipt_id":`, 400, "bukan JSON"},
		{"body kosong", tokenUji, "application/json", ``, 400, "bukan JSON"},
		{"field asing", tokenUji, "application/json", `{"receipt_id":"` + idNota + `","wedding_id":"` + idLain + `"}`, 400, "bukan JSON"},
		{"id bukan UUID", tokenUji, "application/json", `{"receipt_id":"1; drop table receipts"}`, 400, "UUID"},
		{"id kosong", tokenUji, "application/json", `{"receipt_id":""}`, 400, "UUID"},
		{"tanpa id", tokenUji, "application/json", `{}`, 400, "UUID"},
		{"id berupa angka", tokenUji, "application/json", `{"receipt_id":123}`, 400, "bukan JSON"},
		{"data tambahan", tokenUji, "application/json", jsonID(idNota) + `{}`, 400, "data tambahan"},
	}
	for _, k := range kasus {
		status, isi := kirimProses(t, srv, k.token, k.tipe, k.body)
		if status != k.status || !strings.Contains(isi, k.pesan) {
			t.Errorf("%s: dapat %d %q, seharusnya %d memuat %q", k.nama, status, isi, k.status, k.pesan)
		}
	}
	// Tidak satu pun permintaan tidak sah boleh menyentuh database atau AI
	if len(u.db.urutan()) != 0 || ai.jumlahPanggilan() != 0 || u.db.status(idNota) != "menunggu" {
		t.Errorf("permintaan tidak sah tidak boleh menyentuh apa pun: %v", u.db.urutan())
	}
}

func TestEndpointNotaSahMenjawabSelesai(t *testing.T) {
	u := bangunUji(t, &palsuAI{nama: "a", jawaban: []func(context.Context) (*llm.Hasil, error){balasJSON("a", notaBagus)}})
	u.db.notaStandar()
	srv := serverLengkap(t, u.pemroses)

	// UUID huruf besar diterima dan dinormalkan
	status, isi := kirimProses(t, srv, tokenUji, "application/json", jsonID(strings.ToUpper(idNota)))
	var jawab map[string]string
	if status != 200 || json.Unmarshal([]byte(isi), &jawab) != nil || jawab["hasil"] != "selesai" {
		t.Fatalf("dapat %d %q", status, isi)
	}
	if len(jawab) != 1 {
		t.Errorf("jawaban hanya boleh memuat hasil, tanpa data nota: %v", jawab)
	}
	if u.db.jumlahDraf() != 1 {
		t.Error("draf harus dibuat")
	}
	// Pemicu ganda dari Next.js dijawab 200 dan tidak memproses ulang
	status, isi = kirimProses(t, srv, tokenUji, "application/json", jsonID(idNota))
	if status != 200 || !strings.Contains(isi, "sudah_diproses") || u.db.jumlahDraf() != 1 {
		t.Errorf("pemicu ganda: %d %q draf=%d", status, isi, u.db.jumlahDraf())
	}
}

func TestEndpointBukanNotaMenjawab200(t *testing.T) {
	u := bangunUji(t, &palsuAI{nama: "a", jawaban: []func(context.Context) (*llm.Hasil, error){
		balasJSON("a", `{"adalah_nota":false,"alasan":"foto kucing"}`)}})
	u.db.notaStandar()
	status, isi := kirimProses(t, serverLengkap(t, u.pemroses), tokenUji, "application/json", jsonID(idNota))
	if status != 200 || !strings.Contains(isi, "bukan_nota") {
		t.Errorf("dapat %d %q", status, isi)
	}
}

func TestEndpointNotaTidakAda404(t *testing.T) {
	u := bangunUji(t, &palsuAI{nama: "a"})
	status, isi := kirimProses(t, serverLengkap(t, u.pemroses), tokenUji, "application/json", jsonID(idNota))
	if status != 404 || !strings.Contains(isi, "tidak ditemukan") {
		t.Errorf("dapat %d %q", status, isi)
	}
}

func TestEndpointTanpaPenyediaAI503TanpaMenyentuhDatabase(t *testing.T) {
	db := barufakeDB(t)
	db.notaStandar()
	srv := serverLengkap(t, &Pemroses{DB: db.klien(t), Sekarang: jamUji})
	status, isi := kirimProses(t, srv, tokenUji, "application/json", jsonID(idNota))
	if status != 503 || !strings.Contains(isi, "tidak ada kunci penyedia AI") || len(db.urutan()) != 0 {
		t.Errorf("dapat %d %q urutan=%v", status, isi, db.urutan())
	}
}

func TestEndpointGangguanInfrastruktur502DanNotaTetapBisaDicoba(t *testing.T) {
	u := bangunUji(t, &palsuAI{nama: "a", jawaban: []func(context.Context) (*llm.Hasil, error){balasJSON("a", notaBagus)}})
	u.db.notaStandar()
	u.db.suntikGalat("GET storage", 500)
	srv := serverLengkap(t, u.pemroses)

	status, isi := kirimProses(t, srv, tokenUji, "application/json", jsonID(idNota))
	if status != 502 || u.db.status(idNota) != "menunggu" {
		t.Fatalf("dapat %d %q status=%s", status, isi, u.db.status(idNota))
	}
	if strings.Contains(isi, "storage") || strings.Contains(isi, "500") || strings.Contains(isi, "galat sengaja") {
		t.Errorf("rincian internal tidak boleh bocor ke pemanggil: %q", isi)
	}
	if status, _ := kirimProses(t, srv, tokenUji, "application/json", jsonID(idNota)); status != 200 {
		t.Errorf("percobaan berikutnya harus berhasil, dapat %d", status)
	}
}

// Next.js berhenti menunggu setelah 50 detik dan memutus koneksi. Nota yang sudah diklaim
// harus tetap diselesaikan, bukan tertinggal berstatus diproses.
func TestPemrosesanTetapSelesaiWalauPemanggilMemutusKoneksi(t *testing.T) {
	mulai := make(chan struct{})
	lepas := make(chan struct{})
	ai := &palsuAI{nama: "a", jawaban: []func(context.Context) (*llm.Hasil, error){
		func(ctx context.Context) (*llm.Hasil, error) {
			close(mulai)
			<-lepas
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return &llm.Hasil{JSON: []byte(notaBagus), Penyedia: "a", Model: "uji"}, nil
		}}}
	u := bangunUji(t, ai)
	u.db.notaStandar()
	srv := serverLengkap(t, u.pemroses)

	ctx, batal := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/worker/process-receipt", strings.NewReader(jsonID(idNota)))
	req.Header.Set("Authorization", "Bearer "+tokenUji)
	req.Header.Set("Content-Type", "application/json")
	selesai := make(chan struct{})
	go func() {
		defer close(selesai)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()

	<-mulai
	batal() // pemanggil memutus koneksi saat AI masih bekerja
	<-selesai
	time.Sleep(50 * time.Millisecond)
	close(lepas)

	for i := 0; i < 100; i++ {
		if u.db.status(idNota) == "selesai" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if u.db.status(idNota) != "selesai" || u.db.jumlahDraf() != 1 {
		t.Errorf("nota harus selesai walau pemanggil pergi: status=%s draf=%d", u.db.status(idNota), u.db.jumlahDraf())
	}
}
