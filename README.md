# Stockly — Backend

REST API ของ **Stockly** ระบบจัดการสต็อกสินค้าแบบหลายคลัง เขียนด้วย Go และ PostgreSQL

> 🎓 **โปรเจกต์ backend ตัวแรกของผม**
> ปกติทำงานเป็น frontend developer และกำลังเรียน backend อยู่ โปรเจกต์นี้จึงใช้ `net/http` และเขียน SQL เองแทนการใช้ framework หรือ ORM เพื่อให้เห็นว่าข้างใต้ทำงานอย่างไร ในโค้ดมี comment ภาษาไทยอธิบายไว้เยอะ เพราะเขียนเป็นโน้ตการเรียนไปด้วย ถ้ามีคำแนะนำ เปิด issue ไว้ได้เลยครับ

หน้าเว็บอยู่ที่ [stockly-fe](https://github.com/PeerapatKunkid/stockly-fe)

## ทำอะไรได้บ้าง

- **หลายคลังต่อผู้ใช้** แต่ละคลังผูกกับเขตในกรุงเทพฯ และเห็นเฉพาะคลังของตัวเอง
- **สินค้า** เพิ่ม ลบ แก้ไข มี SKU หมวดหมู่ และจุดสั่งซื้อของแต่ละชิ้น
- **รับเข้า เบิกออก และโอนย้ายระหว่างคลัง** ทุกครั้งที่ยอดเปลี่ยนจะถูกบันทึกลงประวัติ
- **แดชบอร์ด** สรุปยอด ความเคลื่อนไหวรายวัน และสินค้าที่เคลื่อนไหวเยอะ
- **อัปโหลดรูปและโมเดล 3D** (`.glb`) ของสินค้า
- **Export CSV** ทั้งรายการสินค้าและประวัติ
- **ข้อกำหนดการใช้งานแบบมีเวอร์ชัน** ต้องยอมรับก่อนจึงใช้ API ข้อมูลคลังได้

## Stack

| ส่วน | ที่ใช้ |
| --- | --- |
| ภาษา | Go 1.27 |
| HTTP / router | `net/http` (standard library) |
| Database | PostgreSQL 17 (รันด้วย Docker Compose) |
| Database driver | [pgx v5](https://github.com/jackc/pgx) + connection pool |
| Auth | JWT ([golang-jwt](https://github.com/golang-jwt/jwt)) + refresh token ใน httpOnly cookie |
| Password hashing | bcrypt (`golang.org/x/crypto`) |

## เริ่มใช้งาน

ต้องมี [Go](https://go.dev/dl/) 1.27.4 ขึ้นไป และ [Docker](https://www.docker.com/)

```bash
git clone https://github.com/PeerapatKunkid/stockly-be.git
cd stockly-be

docker compose up -d --wait   # เปิด PostgreSQL และรอจนพร้อม
go run .                      # เปิด API ที่ http://localhost:8080
```

ตอนเปิดครั้งแรก server จะสร้างตารางและใส่ข้อมูลตัวอย่างให้เอง เข้าใช้ด้วยบัญชี demo `admin` / `admin123`

### Environment variables

ทุกตัวมีค่าเริ่มต้นสำหรับ dev จึงรันได้โดยไม่ต้องตั้งค่า โปรแกรมไม่ได้อ่านไฟล์ `.env` ต้องตั้งผ่าน environment โดยตรง

| ชื่อ | ค่าเริ่มต้น | ใช้ทำอะไร |
| --- | --- | --- |
| `DATABASE_URL` | `postgres://stockly:stockly@localhost:5432/stockly?sslmode=disable` | ที่อยู่ database |
| `JWT_SECRET` | `dev-secret-change-me` | ใช้เซ็น JWT |
| `PORT` | `8080` | port ของ API |
| `UPLOAD_DIR` | `uploads` | โฟลเดอร์เก็บไฟล์ที่อัปโหลด |

> ⚠️ ค่าเริ่มต้นทั้งหมดมีไว้สำหรับ dev เท่านั้น ถ้าจะเปิดให้คนอื่นใช้ ต้องเปลี่ยน `JWT_SECRET` และรหัส database, เอาบัญชี demo ออก และตั้ง cookie เป็น `Secure`

## API

| Method | Path | ใช้ทำอะไร |
| --- | --- | --- |
| **Auth** | | |
| POST | `/api/auth/login` | เข้าสู่ระบบ |
| POST | `/api/auth/refresh` | ขอ access token ใหม่ |
| POST | `/api/auth/logout` | ออกจากระบบ |
| GET | `/api/auth/me` 🔒 | ข้อมูลผู้ใช้ปัจจุบัน |
| GET | `/api/terms` 🔒 | ข้อกำหนดการใช้งาน |
| POST | `/api/auth/accept-terms` 🔒 | ยอมรับข้อกำหนด |
| **คลัง** | | |
| GET, POST | `/api/warehouses` 🔒📄 | ดูทั้งหมด / สร้าง |
| PATCH, DELETE | `/api/warehouses/{id}` 🔒📄 | แก้ไข / ลบ |
| GET | `/api/dashboard?warehouseId=` 🔒📄 | ตัวเลขสรุปของคลัง |
| **สินค้า** | | |
| GET | `/api/items?warehouseId=` 🔒📄 | สินค้าในคลัง |
| GET | `/api/items/low-stock?warehouseId=` 🔒📄 | สินค้าที่ถึงจุดสั่งซื้อ |
| GET | `/api/items/export?warehouseId=` 🔒📄 | ดาวน์โหลด CSV |
| POST | `/api/items` 🔒📄 | เพิ่มสินค้า |
| PATCH, DELETE | `/api/items/{id}` 🔒📄 | แก้ไข / ลบ |
| POST, DELETE | `/api/items/{id}/image` 🔒📄 | รูปสินค้า (PNG, JPEG, WebP ไม่เกิน 5 MB) |
| POST, DELETE | `/api/items/{id}/model` 🔒📄 | โมเดล 3D (`.glb` ไม่เกิน 25 MB) |
| **ความเคลื่อนไหว** | | |
| POST | `/api/items/{id}/movements` 🔒📄 | รับเข้า / เบิกออก |
| POST | `/api/items/{id}/transfer` 🔒📄 | โอนไปอีกคลัง |
| GET | `/api/movements?warehouseId=` 🔒📄 | ประวัติ (กรองด้วย `type`, `limit`) |
| GET | `/api/movements/export?warehouseId=` 🔒📄 | ดาวน์โหลด CSV |

🔒 ต้องส่ง `Authorization: Bearer <access token>` · 📄 ต้องยอมรับข้อกำหนดแล้ว

ไฟล์ที่อัปโหลดเปิดได้ที่ `/uploads/...` โดยไม่ต้อง login

## สิ่งที่ได้เรียนรู้

- **Token 2 ใบ** access token อายุ 15 นาที คู่กับ refresh token อายุ 7 วันที่เปลี่ยนใบใหม่ทุกครั้งที่ใช้ ใน database เก็บเฉพาะ hash
- **Authentication ไม่ใช่ authorization** login แล้วก็ยังต้องเช็คว่าเป็นเจ้าของข้อมูล ไม่อย่างนั้นแค่เปลี่ยน id ใน URL ก็เห็นของคนอื่นได้ (IDOR)
- **Race condition** ถ้าสองคนเบิกพร้อมกัน ยอดต้องไม่ติดลบ จึงให้ database เช็คและลดยอดใน `UPDATE` คำสั่งเดียว
- **Transaction** การโอนย้ายต้องลดต้นทาง เพิ่มปลายทาง และบันทึกประวัติให้สำเร็จทั้งหมด หรือไม่เกิดขึ้นเลย
- **รับไฟล์จากผู้ใช้** จำกัดขนาด ตรวจชนิดจากเนื้อไฟล์จริง และตั้งชื่อไฟล์ใหม่เอง

## โครงสร้างไฟล์

ทุกไฟล์อยู่ใน `package main` แยกตามหน้าที่

```
main.go         จุดเริ่มต้นและ route ทั้งหมด
db.go           เชื่อมต่อ database, สร้างตาราง, ข้อมูลตัวอย่าง
schema.sql      โครงสร้างตาราง
auth.go         login, refresh, logout, JWT
middleware.go   log request และตรวจ token
terms.go        ข้อกำหนดการใช้งาน
warehouses.go   คลังสินค้าและการเช็คสิทธิ์
districts.go    รายชื่อเขตในกรุงเทพฯ
items.go        สินค้า
movements.go    รับเข้า เบิกออก โอนย้าย และประวัติ
dashboard.go    ตัวเลขสรุป
export.go       CSV
media.go        รูปและโมเดล 3D
helpers.go      ตัวช่วยตอบ JSON
```

## ที่ยังขาด

- ยังไม่มี automated test
- ยังไม่มีหน้าหรือ API สมัครสมาชิก มีแค่บัญชี demo
- `schema.sql` รันซ้ำทุกครั้งที่เปิด server ยังไม่ได้ใช้ migration tool
