# Stockly — Backend

REST API for **Stockly**, a multi-warehouse inventory management app, built with Go and PostgreSQL.

> 🎓 **This is my first backend project.**
> I work as a frontend developer and I'm currently learning backend development. I used `net/http` and hand-written SQL instead of a framework or ORM to see how things work underneath. The code has a lot of comments in Thai because they double as my study notes. Suggestions are welcome, so feel free to open an issue.

The web app lives in [stockly-fe](https://github.com/PeerapatKunkid/stockly-fe).

## Features

- **Multiple warehouses per user**, each tied to a Bangkok district and visible only to its owner
- **Items** with a SKU, a category and a reorder point for each one
- **Stock in, stock out and transfers between warehouses**, with every quantity change recorded in the history
- **Dashboard** with totals, daily stock flow and the most active items
- **Image and 3D model uploads** (`.glb`) for items
- **CSV export** for items and stock history
- **Versioned terms of use** that must be accepted before the warehouse API can be used

## Stack

| Part | Technology |
| --- | --- |
| Language | Go 1.27 |
| HTTP / routing | `net/http` (standard library) |
| Database | PostgreSQL 17 (via Docker Compose) |
| Database driver | [pgx v5](https://github.com/jackc/pgx) with a connection pool |
| Auth | JWT ([golang-jwt](https://github.com/golang-jwt/jwt)) and a refresh token in an httpOnly cookie |
| Password hashing | bcrypt (`golang.org/x/crypto`) |

## Getting started

You need [Go](https://go.dev/dl/) 1.27.4 or later and [Docker](https://www.docker.com/).

```bash
git clone https://github.com/PeerapatKunkid/stockly-be.git
cd stockly-be

docker compose up -d --wait   # start PostgreSQL and wait until it is ready
go run .                      # start the API at http://localhost:8080
```

On first run, the server creates the tables and adds sample data. Sign in with the demo account `admin` / `admin123`.

### Environment variables

Every variable has a development default, so no setup is needed to run locally. The app does not read `.env` files; set variables in the environment directly.

| Name | Default | Purpose |
| --- | --- | --- |
| `DATABASE_URL` | `postgres://stockly:stockly@localhost:5432/stockly?sslmode=disable` | Database connection string |
| `JWT_SECRET` | `dev-secret-change-me` | Signs the JWTs |
| `PORT` | `8080` | API port |
| `UPLOAD_DIR` | `uploads` | Folder for uploaded files |

> ⚠️ The defaults are for development only. Before exposing the app to anyone else, change `JWT_SECRET` and the database password, remove the demo account, and mark the cookie as `Secure`.

## API

| Method | Path | Purpose |
| --- | --- | --- |
| **Auth** | | |
| POST | `/api/auth/login` | Sign in |
| POST | `/api/auth/refresh` | Get a new access token |
| POST | `/api/auth/logout` | Sign out |
| GET | `/api/auth/me` 🔒 | Current user |
| GET | `/api/terms` 🔒 | Terms of use |
| POST | `/api/auth/accept-terms` 🔒 | Accept the terms |
| **Warehouses** | | |
| GET, POST | `/api/warehouses` 🔒📄 | List / create |
| PATCH, DELETE | `/api/warehouses/{id}` 🔒📄 | Update / delete |
| GET | `/api/dashboard?warehouseId=` 🔒📄 | Warehouse summary |
| **Items** | | |
| GET | `/api/items?warehouseId=` 🔒📄 | Items in a warehouse |
| GET | `/api/items/low-stock?warehouseId=` 🔒📄 | Items at or below their reorder point |
| GET | `/api/items/export?warehouseId=` 🔒📄 | Download as CSV |
| POST | `/api/items` 🔒📄 | Create an item |
| PATCH, DELETE | `/api/items/{id}` 🔒📄 | Update / delete |
| POST, DELETE | `/api/items/{id}/image` 🔒📄 | Item image (PNG, JPEG or WebP, up to 5 MB) |
| POST, DELETE | `/api/items/{id}/model` 🔒📄 | 3D model (`.glb`, up to 25 MB) |
| **Stock movements** | | |
| POST | `/api/items/{id}/movements` 🔒📄 | Stock in / stock out |
| POST | `/api/items/{id}/transfer` 🔒📄 | Transfer to another warehouse |
| GET | `/api/movements?warehouseId=` 🔒📄 | History (filter with `type` and `limit`) |
| GET | `/api/movements/export?warehouseId=` 🔒📄 | Download as CSV |

🔒 Requires `Authorization: Bearer <access token>` · 📄 Requires accepted terms

Uploaded files are served from `/uploads/...` without authentication.

## What I learned

- **Two-token auth:** a 15-minute access token is paired with a 7-day refresh token that is replaced on every use. The database stores only its hash.
- **Authentication is not authorization:** being signed in is not enough. Without an ownership check, changing an id in the URL would expose someone else's data (IDOR).
- **Race conditions:** stock must not go negative when two people withdraw at once, so the database checks and updates the quantity in a single `UPDATE`.
- **Transactions:** a transfer reduces the source, increases the destination and records the history. Either all of it succeeds or none of it does.
- **Handling uploads:** limit the size, detect the type from the file's contents, and generate the filename on the server.

## Project structure

Everything is in `package main`, split by responsibility.

```
main.go         entry point and all routes
db.go           database connection, table setup, sample data
schema.sql      table definitions
auth.go         login, refresh, logout, JWT
middleware.go   request logging and token checks
terms.go        terms of use
warehouses.go   warehouses and ownership checks
districts.go    list of Bangkok districts
items.go        items
movements.go    stock in, stock out, transfers and history
dashboard.go    summary figures
export.go       CSV export
media.go        images and 3D models
helpers.go      JSON response helpers
```

## Not done yet

- No automated tests
- No sign-up page or API, only the demo account
- `schema.sql` runs on every server start instead of using a migration tool
