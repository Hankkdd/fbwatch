-- 賣場目前被賣家下架的起始時間，NULL 代表正常營業。
--
-- 跟 enabled 分開：enabled 是「你要不要追蹤」，這欄是「賣場現在開不開」。
-- 以前下架時直接把 enabled 關掉，賣家重新上架後沒有人會知道 ——
-- 2026-12 有三個賣場都已經重新上架，卻停了 5 天到快兩個月沒在追。
ALTER TABLE shops ADD COLUMN IF NOT EXISTS offline_since TIMESTAMPTZ;
