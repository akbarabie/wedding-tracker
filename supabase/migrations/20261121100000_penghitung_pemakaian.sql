-- Migrasi 20: penghitung pemakaian anti penyalahgunaan dan pemberitahuan nota ditolak.
--
-- Masalah yang ditutup: trigger batas unggahan di migrasi 18 menghitung baris tabel
-- receipts. Setelah worker bisa menghapus foto yang bukan nota, seseorang bisa
-- mengunggah sampah berulang kali tanpa pernah terkena batas, karena barisnya selalu
-- hilang, lalu kuota gratis penyedia LLM habis. Penghitung di sini berdiri sendiri dan
-- tidak turun walaupun nota dihapus.
--
-- Dua lapis batas, keduanya per hari menurut WIB:
-- 1. Per pengguna. Sengaja bukan per pernikahan: create_wedding tidak membatasi jumlah
--    pernikahan per akun dan pemilik boleh menghapus pernikahannya, sehingga batas per
--    pernikahan bisa direset hanya dengan membuat pernikahan baru.
-- 2. Global, sebagai pemutus darurat bila ada pendaftaran akun massal.
--
-- Jenis pemakaian yang dikenal sekarang hanya 'unggah_nota'. Jenis 'chat' ditambahkan
-- lewat migrasi tersendiri saat chatbot dibangun.

-- ============================================================ batas per jenis
-- Angka batas disimpan sebagai data, bukan ditulis di dalam fungsi, supaya bisa
-- disesuaikan dengan kuota LLM yang berlaku tanpa mengubah kode fungsi.
create table public.batas_pemakaian (
  jenis text primary key check (jenis ~ '^[a-z_]{1,40}$'),
  batas_per_pengguna integer not null check (batas_per_pengguna between 1 and 100000),
  batas_global integer not null check (batas_global between 1 and 1000000),
  check (batas_global >= batas_per_pengguna)
);

-- Angka awal. Batas global 200 masih perkiraan kasar dan perlu disesuaikan setelah
-- kuota harian penyedia LLM yang dipakai worker diverifikasi.
insert into public.batas_pemakaian (jenis, batas_per_pengguna, batas_global)
values ('unggah_nota', 30, 200);

-- ============================================================ penghitung
-- Satu baris per pengguna, jenis, dan hari. Ikut terhapus bila akun pengguna dihapus
-- (hak penghapusan data), tetapi tidak terpengaruh oleh penghapusan nota atau pernikahan.
create table public.penghitung_pemakaian (
  user_id uuid not null references auth.users (id) on delete cascade,
  jenis text not null references public.batas_pemakaian (jenis),
  tanggal date not null,
  jumlah integer not null check (jumlah >= 0),
  primary key (user_id, jenis, tanggal)
);

-- Penghitung global. Sengaja tidak terhubung ke pengguna mana pun, jadi tetap utuh
-- walaupun akun penyalahguna dihapus.
create table public.penghitung_pemakaian_global (
  jenis text not null references public.batas_pemakaian (jenis),
  tanggal date not null,
  jumlah integer not null check (jumlah >= 0),
  primary key (jenis, tanggal)
);

-- Ketiga tabel hanya disentuh lewat fungsi pakai_kuota (security definer). Pengguna
-- login tidak boleh membaca atau mengubahnya langsung. Pencabutan hak dilakukan
-- eksplisit karena Supabase memberi hak bawaan ke anon dan authenticated.
alter table public.batas_pemakaian enable row level security;
alter table public.penghitung_pemakaian enable row level security;
alter table public.penghitung_pemakaian_global enable row level security;

revoke all on public.batas_pemakaian from public, anon, authenticated;
revoke all on public.penghitung_pemakaian from public, anon, authenticated;
revoke all on public.penghitung_pemakaian_global from public, anon, authenticated;

grant all on public.batas_pemakaian to service_role;
grant all on public.penghitung_pemakaian to service_role;
grant all on public.penghitung_pemakaian_global to service_role;

-- ============================================================ fungsi pakai_kuota
-- Memakai satu jatah untuk pengguna yang sedang login dan jenis tertentu, lalu
-- mengembalikan sisa jatah pengguna itu untuk hari ini.
--
-- Identitas diambil dari sesi login (auth.uid), bukan dari parameter, jadi pengguna
-- tidak bisa memakai atau menguras jatah orang lain.
--
-- Atomik: kenaikan hitungan dan pengecekan batas terjadi dalam satu pernyataan
-- insert ... on conflict do update ... where, jadi permintaan paralel tidak bisa
-- melewati batas. Bila lapis global penuh, exception membatalkan juga kenaikan di
-- lapis pengguna, jadi permintaan yang ditolak tidak menghabiskan jatah.
--
-- Kode galat: 42501 bila belum login, 22023 bila jenis tidak dikenal, P0001 (pesan
-- berbahasa Indonesia, aman ditampilkan) bila batas tercapai.
create or replace function public.pakai_kuota(p_jenis text)
returns integer
language plpgsql
security definer
set search_path = ''
as $$
declare
  v_user_id uuid := (select auth.uid());
  v_hari date := (now() at time zone 'Asia/Jakarta')::date;
  v_batas_pengguna integer;
  v_batas_global integer;
  v_jumlah integer;
  v_jumlah_global integer;
begin
  if v_user_id is null then
    raise exception 'Belum masuk' using errcode = '42501';
  end if;

  select b.batas_per_pengguna, b.batas_global
    into v_batas_pengguna, v_batas_global
  from public.batas_pemakaian b
  where b.jenis = p_jenis;

  if not found then
    raise exception 'Jenis pemakaian tidak dikenal' using errcode = '22023';
  end if;

  -- Lapis 1: per pengguna. Bila batas sudah tercapai, klausa where membuat
  -- pembaruan dilewati dan returning tidak mengembalikan baris.
  insert into public.penghitung_pemakaian as p (user_id, jenis, tanggal, jumlah)
  values (v_user_id, p_jenis, v_hari, 1)
  on conflict (user_id, jenis, tanggal)
  do update set jumlah = p.jumlah + 1
  where p.jumlah < v_batas_pengguna
  returning p.jumlah into v_jumlah;

  if v_jumlah is null then
    raise exception 'Batas pemakaian harian sudah tercapai. Coba lagi besok';
  end if;

  -- Lapis 2: global. Urutan penguncian selalu pengguna lalu global, jadi tidak
  -- ada risiko deadlock antar permintaan.
  insert into public.penghitung_pemakaian_global as g (jenis, tanggal, jumlah)
  values (p_jenis, v_hari, 1)
  on conflict (jenis, tanggal)
  do update set jumlah = g.jumlah + 1
  where g.jumlah < v_batas_global
  returning g.jumlah into v_jumlah_global;

  if v_jumlah_global is null then
    raise exception 'Layanan sedang penuh hari ini. Coba lagi besok';
  end if;

  return v_batas_pengguna - v_jumlah;
end;
$$;

revoke all on function public.pakai_kuota(text) from public, anon;
grant execute on function public.pakai_kuota(text) to authenticated;

-- ============================================================ pemberitahuan nota
-- Pesan singkat untuk pengguna ketika worker menolak foto yang bukan nota. Barisnya
-- di receipts dan berkasnya di Storage sudah dihapus, jadi alasannya perlu disimpan
-- di tempat lain supaya pengguna tidak bingung kenapa unggahannya hilang.
-- Sifatnya sementara: worker menghapus yang sudah lama lewat pengecekan terjadwal.
create table public.pemberitahuan_nota (
  id uuid primary key default gen_random_uuid(),
  wedding_id uuid not null references public.weddings (id) on delete cascade,
  pesan text not null check (char_length(btrim(pesan)) between 1 and 300),
  dibaca_pada timestamptz,
  created_at timestamptz not null default now()
);

create index pemberitahuan_nota_wedding_idx
  on public.pemberitahuan_nota (wedding_id, created_at desc);

alter table public.pemberitahuan_nota enable row level security;

-- Anggota pernikahan boleh melihat, menandai sudah dibaca, dan menghapus pesan.
-- Pembuatnya hanya worker (service_role), jadi tidak ada kebijakan insert.
create policy pemberitahuan_nota_select on public.pemberitahuan_nota
  for select to authenticated
  using (public.is_wedding_member(wedding_id));

create policy pemberitahuan_nota_update on public.pemberitahuan_nota
  for update to authenticated
  using (public.is_wedding_member(wedding_id))
  with check (public.is_wedding_member(wedding_id));

create policy pemberitahuan_nota_delete on public.pemberitahuan_nota
  for delete to authenticated
  using (public.is_wedding_member(wedding_id));

revoke all on public.pemberitahuan_nota from public, anon, authenticated;
grant select, delete on public.pemberitahuan_nota to authenticated;
grant update (dibaca_pada) on public.pemberitahuan_nota to authenticated;
grant all on public.pemberitahuan_nota to service_role;
