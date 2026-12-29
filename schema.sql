-- โครงสร้างตาราง (รันทุกครั้งที่ server เปิด)
-- IF NOT EXISTS = มีตารางอยู่แล้วก็ข้ามไป ไม่สร้างซ้ำ ข้อมูลเดิมไม่หาย

-- ผู้ใช้
CREATE TABLE IF NOT EXISTS users (
    id            SERIAL PRIMARY KEY,         -- SERIAL = เลข id เพิ่มเองอัตโนมัติ
    username      TEXT NOT NULL UNIQUE,       -- UNIQUE = ห้าม username ซ้ำ
    name          TEXT NOT NULL,
    password_hash TEXT NOT NULL               -- เก็บ hash ของ bcrypt ไม่ใช่รหัสผ่านจริง
);

-- สินค้า
CREATE TABLE IF NOT EXISTS items (
    id         SERIAL PRIMARY KEY,
    name       TEXT NOT NULL CHECK (name <> ''),
    quantity   INTEGER NOT NULL CHECK (quantity >= 0), -- database กันค่าติดลบให้อีกชั้น
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- refresh token ที่ยังใช้ได้ (logout = ลบแถวทิ้ง)
CREATE TABLE IF NOT EXISTS refresh_tokens (
    token_hash TEXT PRIMARY KEY,              -- เก็บ hash ของ token ไม่ใช่ token จริง
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, -- ลบ user -> token ของเขาหายตาม
    expires_at TIMESTAMPTZ NOT NULL
);

-- ---------- ส่วนที่เพิ่มทีหลัง ----------
-- ตารางที่สร้างไปแล้ว CREATE TABLE IF NOT EXISTS จะข้ามไปเลย ไม่เพิ่มคอลัมน์ใหม่ให้
-- เลยต้องใช้ ALTER TABLE ... ADD COLUMN IF NOT EXISTS เพิ่มคอลัมน์ให้ตารางเดิม (ข้อมูลเดิมไม่หาย)

-- ข้อกำหนดและเงื่อนไข: จำว่าผู้ใช้ยอมรับเวอร์ชันไหนไปแล้ว
-- 0 = ยังไม่เคยยอมรับ, ถ้าวันหน้าแก้เนื้อหาแล้วขยับเวอร์ชัน ทุกคนจะต้องกดยอมรับใหม่
ALTER TABLE users ADD COLUMN IF NOT EXISTS accepted_terms_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS terms_accepted_at TIMESTAMPTZ; -- ยอมรับเมื่อไร (NULL = ยังไม่เคย)

-- จุดสั่งซื้อ: จำนวนเหลือ <= ค่านี้ = สินค้าใกล้หมด (แต่ละสินค้าตั้งไม่เท่ากันได้)
ALTER TABLE items ADD COLUMN IF NOT EXISTS min_stock INTEGER NOT NULL DEFAULT 20 CHECK (min_stock >= 0);

-- ประวัติรับเข้า / เบิกออก (บันทึกอย่างเดียว ไม่แก้ไม่ลบ = audit log)
CREATE TABLE IF NOT EXISTS stock_movements (
    id            SERIAL PRIMARY KEY,
    -- ON DELETE SET NULL = ลบสินค้าแล้วประวัติยังอยู่ แค่ item_id กลายเป็น NULL
    item_id       INTEGER REFERENCES items(id) ON DELETE SET NULL,
    item_name     TEXT NOT NULL,              -- จดชื่อไว้ตอนนั้นเลย สินค้าถูกลบ/เปลี่ยนชื่อ ประวัติก็ยังอ่านรู้เรื่อง
    user_id       INTEGER REFERENCES users(id) ON DELETE SET NULL, -- ใครเป็นคนทำ
    type          TEXT NOT NULL CHECK (type IN ('initial', 'in', 'out')), -- initial = ยอดตั้งต้นตอนเพิ่มสินค้า
    quantity      INTEGER NOT NULL CHECK (quantity > 0),
    balance_after INTEGER NOT NULL CHECK (balance_after >= 0), -- คงเหลือหลังทำรายการ
    note          TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- index = สารบัญ ช่วยให้ ORDER BY created_at DESC เร็วขึ้นตอนข้อมูลเยอะ
CREATE INDEX IF NOT EXISTS stock_movements_created_at_idx ON stock_movements (created_at DESC);

-- รูปสินค้า + โมเดล 3D
-- เก็บแค่ "ชื่อไฟล์" ใน database ตัวไฟล์จริงเก็บในโฟลเดอร์ uploads/ (database ไม่เหมาะเก็บไฟล์ใหญ่)
ALTER TABLE items ADD COLUMN IF NOT EXISTS image_file TEXT; -- NULL = ยังไม่มีรูป
ALTER TABLE items ADD COLUMN IF NOT EXISTS model_file TEXT; -- NULL = ไม่มีไฟล์ .glb (หน้าบ้านจะสร้าง 3D จากรูปทรงแทน)
-- รูปทรงที่ใช้สร้าง 3D อัตโนมัติ (ทุกสินค้ามี 3D เสมอ แม้ไม่ได้อัปโหลดโมเดล)
ALTER TABLE items ADD COLUMN IF NOT EXISTS model_shape TEXT NOT NULL DEFAULT 'box'
    CHECK (model_shape IN ('box', 'roll', 'sheet', 'bottle', 'can', 'bag'));

-- ---------- หลายคลังสินค้า ----------
-- 1 ผู้ใช้มีได้หลายคลัง, สินค้า 1 ชิ้นอยู่ใน 1 คลัง
CREATE TABLE IF NOT EXISTS warehouses (
    id         SERIAL PRIMARY KEY,
    owner_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name       TEXT NOT NULL CHECK (name <> ''),
    district   TEXT NOT NULL,          -- เขตในกรุงเทพฯ (ตรวจกับรายชื่อใน districts.go)
    address    TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ทุกผู้ใช้ที่ยังไม่มีคลัง -> สร้าง "คลังหลัก" ให้ 1 คลัง (ข้อมูลเดิมจะได้มีบ้าน)
INSERT INTO warehouses (owner_id, name, district)
SELECT u.id, 'คลังหลัก', 'บางรัก' FROM users u
WHERE NOT EXISTS (SELECT 1 FROM warehouses w WHERE w.owner_id = u.id);

-- สินค้าอยู่ในคลังไหน (ลบคลัง -> สินค้าในคลังหายตาม)
ALTER TABLE items ADD COLUMN IF NOT EXISTS warehouse_id INTEGER REFERENCES warehouses(id) ON DELETE CASCADE;
-- สินค้าเดิมที่ยังไม่มีคลัง -> ย้ายเข้าคลังแรกของระบบ
UPDATE items SET warehouse_id = (SELECT min(id) FROM warehouses) WHERE warehouse_id IS NULL;
ALTER TABLE items ALTER COLUMN warehouse_id SET NOT NULL;

-- รหัสสินค้า (SKU) + หมวดหมู่
ALTER TABLE items ADD COLUMN IF NOT EXISTS sku TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT '';
-- SKU ห้ามซ้ำในคลังเดียวกัน (ยกเว้นค่าว่าง) = partial unique index
CREATE UNIQUE INDEX IF NOT EXISTS items_warehouse_sku_idx ON items (warehouse_id, sku) WHERE sku <> '';

-- ประวัติ: รู้ว่าเกิดในคลังไหน + โอนย้ายไป/มาจากคลังไหน
ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS warehouse_id INTEGER REFERENCES warehouses(id) ON DELETE CASCADE;
ALTER TABLE stock_movements ADD COLUMN IF NOT EXISTS ref_warehouse_id INTEGER REFERENCES warehouses(id) ON DELETE SET NULL;
UPDATE stock_movements m SET warehouse_id = i.warehouse_id FROM items i WHERE m.item_id = i.id AND m.warehouse_id IS NULL;
UPDATE stock_movements SET warehouse_id = (SELECT min(id) FROM warehouses) WHERE warehouse_id IS NULL;
ALTER TABLE stock_movements ALTER COLUMN warehouse_id SET NOT NULL;
-- เพิ่มประเภท transfer_in / transfer_out (โอนย้ายระหว่างคลัง): ลบเงื่อนไขเดิมแล้วสร้างใหม่
ALTER TABLE stock_movements DROP CONSTRAINT IF EXISTS stock_movements_type_check;
ALTER TABLE stock_movements ADD CONSTRAINT stock_movements_type_check
    CHECK (type IN ('initial', 'in', 'out', 'transfer_in', 'transfer_out'));
CREATE INDEX IF NOT EXISTS stock_movements_warehouse_idx ON stock_movements (warehouse_id, created_at DESC);
