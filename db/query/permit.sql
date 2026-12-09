-- name: CreatePermit :one
INSERT INTO "Permit" (
    id, book_id, role, user_id
) VALUES (
    $1, $2, $3, $4
)
RETURNING *;

-- name: GetPermit :one
SELECT * FROM "Permit" 
WHERE id = $1;

-- name: ListPermits :many
SELECT * FROM "Permit" 
WHERE book_id = $1
ORDER BY created_at DESC;

-- name: UpdatePermit :one
UPDATE "Permit" 
SET 
  role = COALESCE(sqlc.narg(role), role),
  user_id = COALESCE(sqlc.narg(user_id), user_id)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: DeletePermit :exec
DELETE FROM "Permit" WHERE id = $1;

-- name: GetPermitsByUserID :many
SELECT * FROM "Permit" 
WHERE user_id = $1
ORDER BY created_at DESC;

-- name: GetPermitByBookIDAndUserID :one
SELECT * FROM "Permit" 
WHERE book_id = $1 AND user_id = $2;

-- name: CheckUserAccessToBook :one
SELECT EXISTS(
    SELECT 1 FROM "Permit" 
    WHERE book_id = $1 AND user_id = $2
) as has_access;

-- name: CheckUserRoleForBook :one
SELECT role FROM "Permit" 
WHERE book_id = $1 AND user_id = $2;

-- name: ListPermitsWithUserInfo :many
SELECT p.id, p.book_id, p.user_id, p.role, u.name as user_name
FROM "Permit" p
JOIN "User" u ON p.user_id = u.id
WHERE p.book_id = $1
ORDER BY p.created_at DESC;

-- 最後の owner を守る変更・削除 (permit サービスの UpdatePermit / DeletePermit)。
-- 同じ Book の owner の行を FOR UPDATE で押さえてから数えるので、2 人の
-- owner が同時に互いを (または自分を) 下げても、後から来た方は先の変更が
-- 確定した後の人数で判定され、owner が 0 人にはならない。
-- 条件を満たさない時は 0 行 (呼び出し側で「最後の owner」として断る)。

-- name: DeletePermitKeepingOwner :execrows
WITH target AS (
  SELECT t.book_id, t.role FROM "Permit" t WHERE t.id = sqlc.arg(id)
), owners AS (
  SELECT o.id FROM "Permit" o
  WHERE o.book_id = (SELECT book_id FROM target) AND o.role = 'owner'
  ORDER BY o.id
  FOR UPDATE
)
DELETE FROM "Permit"
WHERE "Permit".id = sqlc.arg(id)
  AND ((SELECT role FROM target) <> 'owner' OR (SELECT count(*) FROM owners) > 1);

-- name: UpdatePermitRoleKeepingOwner :one
WITH target AS (
  SELECT t.book_id, t.role FROM "Permit" t WHERE t.id = sqlc.arg(id)
), owners AS (
  SELECT o.id FROM "Permit" o
  WHERE o.book_id = (SELECT book_id FROM target) AND o.role = 'owner'
  ORDER BY o.id
  FOR UPDATE
)
UPDATE "Permit"
SET role = sqlc.arg(new_role)::role
WHERE "Permit".id = sqlc.arg(id)
  AND (sqlc.arg(new_role)::role = 'owner'
       OR (SELECT role FROM target) <> 'owner'
       OR (SELECT count(*) FROM owners) > 1)
RETURNING *;
