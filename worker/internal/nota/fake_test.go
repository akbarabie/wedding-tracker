package nota

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akbarabie/wedding-tracker/worker/internal/llm"
	"github.com/akbarabie/wedding-tracker/worker/internal/supabase"
)

const (
	idPernikahan = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	idLain       = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	idNota       = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	idBerkas     = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
)

var (
	jpegUji = []byte{0xff, 0xd8, 0xff, 0xe0, 0, 0x10, 'J', 'F', 'I', 'F', 0, 1, 2, 3}
	pdfUji  = []byte("%PDF-1.7\n1 0 obj\n")
)

// jam tetap: 2026-12-01 17:30 UTC adalah 2026-12-02 00:30 WIB, sengaja melintasi pergantian hari
func jamUji() time.Time { return time.Date(2026, 12, 1, 17, 30, 0, 0, time.UTC) }

const hariIniWIBUji = "2026-12-02"

// catatan satu permintaan yang diterima server palsu
type catatan struct {
	metode string
	tabel  string
	query  url.Values
	body   map[string]any
}

// fakeDB meniru bagian PostgREST dan Storage yang dipakai pemroses, termasuk constraint
// tabel expenses dan pemberitahuan_nota, supaya galat penyusunan data ketahuan di uji.
type fakeDB struct {
	mu            sync.Mutex
	receipts      map[string]map[string]any
	expenses      map[string]map[string]any
	pemberitahuan []map[string]any
	objek         map[string][]byte
	log           []catatan
	suntik        map[string][]int // "METHOD tabel" -> daftar status galat yang dipakai berurutan
	seq           int
	srv           *httptest.Server
}

func barufakeDB(t *testing.T) *fakeDB {
	t.Helper()
	f := &fakeDB{
		receipts: map[string]map[string]any{}, expenses: map[string]map[string]any{},
		objek: map[string][]byte{}, suntik: map[string][]int{},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.layani))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeDB) klien(t *testing.T) *supabase.Klien {
	t.Helper()
	k, err := supabase.Baru(f.srv.URL, "sb_secret_uji_0123456789abcdefghij")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// tambahNota menyiapkan baris receipts berstatus menunggu beserta berkasnya di Storage
func (f *fakeDB) tambahNota(id, wedding, path string, isi []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.receipts[id] = map[string]any{
		"id": id, "wedding_id": wedding, "path_gambar": path, "status_proses": "menunggu",
		"expense_id": nil, "hasil_ekstraksi": nil, "pesan_galat": nil,
	}
	if isi != nil {
		f.objek[path] = isi
	}
}

func (f *fakeDB) notaStandar() string {
	path := idPernikahan + "/" + idBerkas + ".jpg"
	f.tambahNota(idNota, idPernikahan, path, jpegUji)
	return path
}

func (f *fakeDB) status(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ada := f.receipts[id]; ada {
		return fmt.Sprint(r["status_proses"])
	}
	return "(terhapus)"
}

func (f *fakeDB) bidang(id, nama string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.receipts[id][nama]
}

func (f *fakeDB) jumlahDraf() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.expenses)
}

func (f *fakeDB) drafPertama() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.expenses {
		return e
	}
	return nil
}

func (f *fakeDB) adaObjek(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ada := f.objek[path]
	return ada
}

func (f *fakeDB) urutan() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var hasil []string
	for _, c := range f.log {
		hasil = append(hasil, c.metode+" "+c.tabel)
	}
	return hasil
}

func (f *fakeDB) hitung(metode, tabel string) int {
	n := 0
	for _, u := range f.urutan() {
		if u == metode+" "+tabel {
			n++
		}
	}
	return n
}

// suntikGalat membuat n permintaan berikutnya ke "METHOD tabel" dijawab status tertentu
func (f *fakeDB) suntikGalat(kunci string, status ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.suntik[kunci] = append(f.suntik[kunci], status...)
}

func (f *fakeDB) layani(w http.ResponseWriter, r *http.Request) {
	isi, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()

	tabel := ""
	switch {
	case strings.HasPrefix(r.URL.Path, "/rest/v1/"):
		tabel = strings.TrimPrefix(r.URL.Path, "/rest/v1/")
	case strings.HasPrefix(r.URL.Path, "/storage/v1/object/"):
		tabel = "storage"
	}
	var body map[string]any
	_ = json.Unmarshal(isi, &body)
	f.log = append(f.log, catatan{metode: r.Method, tabel: tabel, query: r.URL.Query(), body: body})

	kunci := r.Method + " " + tabel
	if daftar := f.suntik[kunci]; len(daftar) > 0 {
		status := daftar[0]
		f.suntik[kunci] = daftar[1:]
		tulis(w, status, `{"code":"XX000","message":"galat sengaja"}`)
		return
	}

	if tabel == "storage" {
		f.layaniStorage(w, r, isi)
		return
	}
	f.layaniREST(w, r, tabel, body)
}

func tulis(w http.ResponseWriter, status int, isi string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	io.WriteString(w, isi)
}

func (f *fakeDB) layaniStorage(w http.ResponseWriter, r *http.Request, isi []byte) {
	path := strings.TrimPrefix(r.URL.Path, "/storage/v1/object/nota")
	path = strings.TrimPrefix(path, "/")
	switch r.Method {
	case http.MethodGet:
		data, ada := f.objek[path]
		if !ada {
			tulis(w, 400, `{"statusCode":"404","error":"not_found","message":"Object not found"}`)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write(data)
	case http.MethodDelete:
		var b struct {
			Prefixes []string `json:"prefixes"`
		}
		_ = json.Unmarshal(isi, &b)
		for _, p := range b.Prefixes {
			delete(f.objek, p)
		}
		tulis(w, 200, `[]`)
	default:
		tulis(w, 405, `{}`)
	}
}

func (f *fakeDB) tabelData(nama string) map[string]map[string]any {
	switch nama {
	case "receipts":
		return f.receipts
	case "expenses":
		return f.expenses
	}
	return nil
}

func cocok(baris map[string]any, query url.Values) bool {
	for kolom, nilai := range query {
		if kolom == "select" || kolom == "order" || kolom == "limit" {
			continue
		}
		wajib := strings.TrimPrefix(nilai[0], "eq.")
		if fmt.Sprint(baris[kolom]) != wajib {
			return false
		}
	}
	return true
}

func salin(m map[string]any) map[string]any {
	n := make(map[string]any, len(m))
	for k, v := range m {
		n[k] = v
	}
	return n
}

func (f *fakeDB) layaniREST(w http.ResponseWriter, r *http.Request, tabel string, body map[string]any) {
	q := r.URL.Query()
	minta := strings.Contains(r.Header.Get("Prefer"), "return=representation")

	switch r.Method {
	case http.MethodGet:
		data := f.tabelData(tabel)
		if data == nil {
			tulis(w, 404, `{"code":"42P01","message":"tabel tidak ada"}`)
			return
		}
		hasil := []map[string]any{}
		for _, b := range data {
			if cocok(b, q) {
				hasil = append(hasil, salin(b))
			}
		}
		out, _ := json.Marshal(hasil)
		tulis(w, 200, string(out))

	case http.MethodPatch:
		data := f.tabelData(tabel)
		if data == nil {
			tulis(w, 404, `{"code":"42P01","message":"tabel tidak ada"}`)
			return
		}
		hasil := []map[string]any{}
		for _, b := range data {
			if !cocok(b, q) {
				continue
			}
			for k, v := range body {
				b[k] = v
			}
			hasil = append(hasil, salin(b))
		}
		if minta {
			out, _ := json.Marshal(hasil)
			tulis(w, 200, string(out))
			return
		}
		w.WriteHeader(204)

	case http.MethodDelete:
		data := f.tabelData(tabel)
		for id, b := range data {
			if cocok(b, q) {
				delete(data, id)
			}
		}
		w.WriteHeader(204)

	case http.MethodPost:
		f.sisip(w, tabel, body, minta)

	default:
		tulis(w, 405, `{}`)
	}
}

// sisip meniru constraint database: pelanggaran dijawab 400 berkode 23514 seperti PostgREST
func (f *fakeDB) sisip(w http.ResponseWriter, tabel string, body map[string]any, minta bool) {
	galat := func(pesan string) { tulis(w, 400, `{"code":"23514","message":"`+pesan+`"}`) }
	f.seq++
	id := fmt.Sprintf("eeeeeeee-eeee-4eee-8eee-%012d", f.seq)

	switch tabel {
	case "expenses":
		nominal, _ := body["nominal"].(float64)
		if nominal <= 0 {
			galat("expenses_nominal_check")
			return
		}
		if body["wedding_id"] == nil || body["wedding_id"] == "" {
			galat("wedding_id wajib")
			return
		}
		if body["sumber"] != "ekstraksi_ai" && body["sumber"] != "manual" {
			galat("expenses_sumber_check")
			return
		}
		if body["status_entri"] != "draf" {
			// final wajib kategori dan vendor, dan worker hanya boleh membuat draf
			galat("expenses_final_wajib_lengkap")
			return
		}
		if _, err := time.Parse("2006-01-02", fmt.Sprint(body["tanggal"])); err != nil {
			galat("tanggal tidak valid")
			return
		}
		baris := salin(body)
		baris["id"] = id
		baris["category_id"], baris["vendor_id"] = nil, nil
		f.expenses[id] = baris
		if minta {
			out, _ := json.Marshal([]map[string]any{baris})
			tulis(w, 201, string(out))
			return
		}
		w.WriteHeader(201)

	case "pemberitahuan_nota":
		pesan := strings.TrimSpace(fmt.Sprint(body["pesan"]))
		if n := len([]rune(pesan)); n < 1 || n > 300 {
			galat("pemberitahuan_nota_pesan_check")
			return
		}
		f.pemberitahuan = append(f.pemberitahuan, salin(body))
		w.WriteHeader(201)

	default:
		tulis(w, 404, `{"code":"42P01","message":"tabel tidak ada"}`)
	}
}

// palsuAI adalah penyedia AI tiruan. Jawabannya diambil dari antrean menurut urutan pemanggilan.
type palsuAI struct {
	mu        sync.Mutex
	nama      string
	jawaban   []func(ctx context.Context) (*llm.Hasil, error)
	panggilan int
	terakhir  llm.Permintaan
	mampu     func(mime string, ukuran int) bool
}

func (p *palsuAI) Nama() string  { return p.nama }
func (p *palsuAI) Model() string { return "uji" }
func (p *palsuAI) Mampu(mime string, ukuran int) bool {
	if p.mampu != nil {
		return p.mampu(mime, ukuran)
	}
	return true
}
func (p *palsuAI) Hasilkan(ctx context.Context, perm llm.Permintaan) (*llm.Hasil, error) {
	p.mu.Lock()
	p.panggilan++
	p.terakhir = perm
	i := p.panggilan - 1
	var fn func(context.Context) (*llm.Hasil, error)
	if i < len(p.jawaban) {
		fn = p.jawaban[i]
	} else if len(p.jawaban) > 0 {
		fn = p.jawaban[len(p.jawaban)-1]
	}
	p.mu.Unlock()
	if fn == nil {
		return nil, &llm.Galat{Penyedia: p.nama, Model: "uji", Jenis: llm.JenisSementara}
	}
	return fn(ctx)
}

func (p *palsuAI) jumlahPanggilan() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.panggilan
}

func balasJSON(nama, isi string) func(context.Context) (*llm.Hasil, error) {
	return func(context.Context) (*llm.Hasil, error) {
		return &llm.Hasil{JSON: []byte(isi), Penyedia: nama, Model: "uji", TokenMasuk: 1000, TokenKeluar: 50}, nil
	}
}

func balasGalat(jenis llm.Jenis) func(context.Context) (*llm.Hasil, error) {
	return func(context.Context) (*llm.Hasil, error) {
		return nil, &llm.Galat{Penyedia: "x", Model: "uji", Jenis: jenis, Status: 429}
	}
}

const notaBagus = `{"adalah_nota":true,"nama_toko":"Toko Berkah Jaya","tanggal":"2026-11-20","total_rupiah":246000,"kategori_perkiraan":"dekorasi"}`

type uji struct {
	pemroses *Pemroses
	db       *fakeDB
	ai       []*palsuAI
	log      *strings.Builder
}

// bangunUji menyusun Pemroses sungguhan di atas klien Supabase sungguhan (menuju server palsu)
// dan rantai AI sungguhan (berisi penyedia palsu).
func bangunUji(t *testing.T, ai ...*palsuAI) *uji {
	t.Helper()
	db := barufakeDB(t)
	var daftar []llm.Penyedia
	for _, a := range ai {
		daftar = append(daftar, a)
	}
	rantai, err := llm.BaruRantai(daftar, llm.OpsiRantai{WaktuSisaMin: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	return &uji{
		db: db, ai: ai, log: &log,
		pemroses: &Pemroses{DB: db.klien(t), LLM: rantai, Sekarang: jamUji, Log: slogKe(&log)},
	}
}
