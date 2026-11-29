package supabase

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// ErrObjekTerlaluBesar dikembalikan bila berkas di Storage melebihi batas yang diminta.
var ErrObjekTerlaluBesar = errors.New("supabase: ukuran berkas melebihi batas")

var (
	polaBucket       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	polaSegmen       = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	batasPanjangPath = 500
)

// validasiPath menolak path yang bisa dipakai keluar dari folder yang dimaksud. Path
// berasal dari kolom database yang diisi pengguna, jadi tidak dipercaya. Setiap segmen
// dibatasi ke huruf, angka, titik, garis bawah, dan strip, dan segmen "." serta ".."
// ditolak.
func validasiPath(path string) error {
	if path == "" || len(path) > batasPanjangPath {
		return errors.New("supabase: path berkas tidak valid")
	}
	for _, segmen := range strings.Split(path, "/") {
		if segmen == "." || segmen == ".." || !polaSegmen.MatchString(segmen) {
			return errors.New("supabase: path berkas tidak valid")
		}
	}
	return nil
}

func alamatObjek(dasar, bucket, path string) (string, error) {
	if !polaBucket.MatchString(bucket) {
		return "", errors.New("supabase: nama bucket tidak valid")
	}
	if err := validasiPath(path); err != nil {
		return "", err
	}
	segmen := strings.Split(path, "/")
	for i, s := range segmen {
		segmen[i] = url.PathEscape(s)
	}
	return dasar + "/storage/v1/object/" + bucket + "/" + strings.Join(segmen, "/"), nil
}

// UnduhObjek mengambil satu berkas dari bucket privat. Ukuran dibatasi: bila Content-Length
// sudah melebihi batas, berkas ditolak tanpa dibaca, dan bila tidak diumumkan, pembacaan
// dihentikan begitu melewati batas. Jenis isi dari server dikembalikan apa adanya sebagai
// petunjuk saja. Pemanggil tetap harus mengenali jenis berkas dari isinya.
func (k *Klien) UnduhObjek(ctx context.Context, bucket, path string, batas int64) ([]byte, string, error) {
	if batas <= 0 {
		return nil, "", errors.New("supabase: batas ukuran harus lebih dari nol")
	}
	alamat, err := alamatObjek(k.dasar, bucket, path)
	if err != nil {
		return nil, "", err
	}
	req, err := k.permintaan(ctx, http.MethodGet, alamat, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := k.kirim(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	if resp.ContentLength > batas {
		return nil, "", ErrObjekTerlaluBesar
	}
	isi, err := io.ReadAll(io.LimitReader(resp.Body, batas+1))
	if err != nil {
		return nil, "", fmt.Errorf("supabase: gagal membaca berkas: %w", err)
	}
	if int64(len(isi)) > batas {
		return nil, "", ErrObjekTerlaluBesar
	}
	return isi, resp.Header.Get("Content-Type"), nil
}

// HapusObjek menghapus berkas dari bucket lewat API Storage, yang juga membersihkan
// metadatanya. Jangan menghapus lewat SQL pada tabel storage.objects, karena berkas
// fisiknya tertinggal dan tetap memakan kuota.
func (k *Klien) HapusObjek(ctx context.Context, bucket string, paths ...string) error {
	if !polaBucket.MatchString(bucket) {
		return errors.New("supabase: nama bucket tidak valid")
	}
	if len(paths) == 0 {
		return errors.New("supabase: tidak ada path yang dihapus")
	}
	for _, p := range paths {
		if err := validasiPath(p); err != nil {
			return err
		}
	}
	isi, err := json.Marshal(map[string][]string{"prefixes": paths})
	if err != nil {
		return fmt.Errorf("supabase: gagal menyusun isi permintaan: %w", err)
	}
	req, err := k.permintaan(ctx, http.MethodDelete, k.dasar+"/storage/v1/object/"+bucket, bytes.NewReader(isi))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := k.kirim(req)
	if err != nil {
		return err
	}
	return bacaJSON(resp, nil)
}
