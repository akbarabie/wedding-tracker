package supabase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
)

// Nama tabel dan fungsi hanya berasal dari kode kita, tetapi tetap divalidasi supaya
// kesalahan ketik tidak berubah menjadi path yang tidak diinginkan.
var polaNama = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func alamatREST(dasar, bagian string, query url.Values) string {
	alamat := dasar + "/rest/v1/" + bagian
	if len(query) > 0 {
		alamat += "?" + query.Encode()
	}
	return alamat
}

func (k *Klien) rest(ctx context.Context, metode, bagian string, query url.Values, body any, prefer string, hasil any) error {
	// Dideklarasikan sebagai io.Reader, bukan *bytes.Reader, supaya body kosong benar-benar
	// nil. Pointer nil di dalam interface membuat http.NewRequest panik.
	var pembaca io.Reader
	if body != nil {
		isi, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("supabase: gagal menyusun isi permintaan: %w", err)
		}
		pembaca = bytes.NewReader(isi)
	}

	r, err := k.permintaan(ctx, metode, alamatREST(k.dasar, bagian, query), pembaca)
	if err != nil {
		return err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Accept", "application/json")
	if prefer != "" {
		r.Header.Set("Prefer", prefer)
	}

	resp, err := k.kirim(r)
	if err != nil {
		return err
	}
	return bacaJSON(resp, hasil)
}

// Pilih menjalankan GET pada tabel atau view. Kolom, filter, urutan, dan batas diberikan
// lewat query, misalnya select=*&id=eq.<uuid>. Nilai di query di-escape otomatis.
func (k *Klien) Pilih(ctx context.Context, tabel string, query url.Values, hasil any) error {
	if !polaNama.MatchString(tabel) {
		return errors.New("supabase: nama tabel tidak valid")
	}
	return k.rest(ctx, "GET", tabel, query, nil, "", hasil)
}

// Sisipkan menjalankan INSERT. Bila hasil tidak nil, baris yang tersimpan dikembalikan.
func (k *Klien) Sisipkan(ctx context.Context, tabel string, isi any, hasil any) error {
	if !polaNama.MatchString(tabel) {
		return errors.New("supabase: nama tabel tidak valid")
	}
	prefer := "return=minimal"
	if hasil != nil {
		prefer = "return=representation"
	}
	return k.rest(ctx, "POST", tabel, nil, isi, prefer, hasil)
}

// Perbarui menjalankan UPDATE dan mengembalikan baris yang terkena. Filter wajib ada,
// karena PATCH tanpa filter mengubah seluruh isi tabel. Jumlah baris yang dikembalikan
// dipakai untuk klaim atomik: pembaruan bersyarat yang mengenai nol baris berarti
// kondisinya sudah tidak terpenuhi, misalnya nota sudah diambil proses lain.
func (k *Klien) Perbarui(ctx context.Context, tabel string, filter url.Values, isi any, hasil any) error {
	if !polaNama.MatchString(tabel) {
		return errors.New("supabase: nama tabel tidak valid")
	}
	if len(filter) == 0 {
		return errors.New("supabase: pembaruan tanpa filter ditolak")
	}
	return k.rest(ctx, "PATCH", tabel, filter, isi, "return=representation", hasil)
}

// Hapus menjalankan DELETE. Filter wajib ada dengan alasan yang sama seperti Perbarui.
func (k *Klien) Hapus(ctx context.Context, tabel string, filter url.Values) error {
	if !polaNama.MatchString(tabel) {
		return errors.New("supabase: nama tabel tidak valid")
	}
	if len(filter) == 0 {
		return errors.New("supabase: penghapusan tanpa filter ditolak")
	}
	return k.rest(ctx, "DELETE", tabel, filter, nil, "return=minimal", nil)
}

// Rpc memanggil fungsi Postgres lewat POST /rest/v1/rpc/<nama>.
func (k *Klien) Rpc(ctx context.Context, fungsi string, argumen any, hasil any) error {
	if !polaNama.MatchString(fungsi) {
		return errors.New("supabase: nama fungsi tidak valid")
	}
	if argumen == nil {
		argumen = map[string]any{}
	}
	return k.rest(ctx, "POST", "rpc/"+fungsi, nil, argumen, "", hasil)
}
