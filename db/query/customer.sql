-- name: CreateCustomer :one
-- custom_fields は COALESCE で '{}' に倒す。Go 側の []byte はゼロ値 nil が
-- SQL NULL として渡るため、この列を意識していない呼び出し元 (既存コード・
-- 将来の新規コード) が NOT NULL 制約で落ちるのを防ぐ。
INSERT INTO "Customer" (
    id, book_id, phone, category, name, corporation, address, memo, mail, custom_fields
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, COALESCE(sqlc.arg(custom_fields)::jsonb, '{}'::jsonb)
) RETURNING *;

-- name: GetCustomer :one
SELECT
    id,
    book_id,
    phone,
    category,
    name,
    corporation,
    address,
    memo,
    mail,
    custom_fields,
    updated_at,
    created_at
FROM "Customer"
WHERE id = $1;

-- name: GetCustomerByBookId :one
SELECT
    id,
    book_id,
    phone,
    category,
    name,
    corporation,
    address,
    memo,
    mail,
    custom_fields,
    updated_at,
    created_at
FROM "Customer"
WHERE book_id = $1;

-- name: ListCustomers :many
SELECT
    id,
    book_id,
    phone,
    category,
    name,
    corporation,
    address,
    memo,
    mail,
    custom_fields,
    updated_at,
    created_at
FROM "Customer"
WHERE book_id = $1
ORDER BY updated_at DESC
LIMIT $2
OFFSET $3;

-- name: CountCustomersByBook :one
SELECT count(*) FROM "Customer" WHERE book_id = $1;

-- name: ListAllCustomers :many
SELECT
    id,
    book_id,
    phone,
    category,
    name,
    corporation,
    address,
    memo,
    mail,
    custom_fields,
    updated_at,
    created_at
FROM "Customer"
ORDER BY created_at ASC;

-- name: UpdateCustomer :one
UPDATE "Customer"
SET
    phone = COALESCE(sqlc.narg(phone), phone),
    category = COALESCE(sqlc.narg(category), category),
    name = COALESCE(sqlc.narg(name), name),
    corporation = COALESCE(sqlc.narg(corporation), corporation),
    address = COALESCE(sqlc.narg(address), address),
    memo = COALESCE(sqlc.narg(memo), memo),
    mail = COALESCE(sqlc.narg(mail), mail),
    custom_fields = COALESCE(sqlc.narg(custom_fields), custom_fields),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetCustomerCustomFieldIfAbsent :one
-- custom_fields の 1 キーだけを「無いとき (または空文字のとき) だけ」足す。
-- 他のキーは jsonb の || で残す (UpdateCustomer の custom_fields は全置換なので
-- 使わない)。既に値があれば何も変えず、その値を返す — 戻り値は常に
-- 「保存されている値」なので、呼び出し側はそれを差し込めばよい。
-- 送信 worker が自動で書く値 (offer_deadline) 用。人の編集ではないので
-- updated_at は動かさない (顧客一覧が updated_at 順で並ぶため)。
-- 該当行が無ければ pgx.ErrNoRows。
UPDATE "Customer"
SET custom_fields = CASE
        WHEN COALESCE(custom_fields ->> sqlc.arg(key)::text, '') = ''
            THEN custom_fields || jsonb_build_object(sqlc.arg(key)::text, sqlc.arg(value)::text)
        ELSE custom_fields
    END
WHERE id = sqlc.arg(id)
RETURNING COALESCE(custom_fields ->> sqlc.arg(key)::text, '')::text AS stored_value;

-- name: DeleteCustomer :exec
DELETE FROM "Customer" WHERE id = $1;

-- name: GetCustomerCount :one
SELECT COUNT(*) FROM "Customer" WHERE book_id = $1;

-- name: GetCustomerCountByCorporation :one
SELECT COUNT(*) FROM "Customer" WHERE book_id = $1 AND corporation = $2;

-- name: GetCustomerCountByCategory :one
SELECT COUNT(*) FROM "Customer" WHERE book_id = $1 AND category = $2;

-- name: GetCustomerCountByAddress :one
SELECT COUNT(*) FROM "Customer" WHERE book_id = $1 AND address = $2;

-- name: GetCustomerCountByDate :one
SELECT COUNT(*) FROM "Customer" WHERE book_id = $1 AND created_at >= $2 AND created_at <= $3;

-- name: FindCustomerByBookAndEmail :one
-- MCP create_customer の upsert 判定用。book 内で Customer.mail / Contact.mail の
-- どちらかが一致する最初の Customer を返す。
SELECT customer_id FROM (
    SELECT c.id AS customer_id, 1 AS priority
    FROM "Customer" c
    WHERE c.book_id = $1 AND c.mail = $2 AND c.mail <> ''
    UNION ALL
    SELECT ct.customer_id, 2 AS priority
    FROM "Contact" ct
    JOIN "Customer" c ON c.id = ct.customer_id
    WHERE c.book_id = $1 AND ct.mail = $2 AND ct.mail <> ''
) hits
ORDER BY priority
LIMIT 1;

-- name: ListAllCustomersByBook :many
-- Phase 28a: CreateCampaign の book_ids 展開用。指定 Book 群の全顧客を返す
-- (列は GetCustomersByIDs と同じ形 — スナップショット組み立てで union する)。
SELECT id, book_id, name, corporation, mail, phone, address, category
FROM "Customer"
WHERE book_id = ANY(sqlc.arg(book_ids)::uuid[]);

-- name: GetCustomerBookID :one
-- 権限確認用: 顧客の属する Book だけを引く (auth.CheckCustomerPermission)。
SELECT book_id FROM "Customer"
WHERE id = $1;
