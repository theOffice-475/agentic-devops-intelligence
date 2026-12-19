import json
import os
import uuid
from contextlib import asynccontextmanager
from decimal import Decimal

import asyncpg
import httpx
import redis.asyncio as redis
from fastapi import FastAPI, Header, HTTPException, Request
from pydantic import BaseModel, Field

from demo.observability import instrument_app, logger, record_request

DATABASE_URL = os.getenv("DATABASE_URL", "postgresql://project:project@localhost:5432/project_one")
REDIS_URL = os.getenv("REDIS_URL", "redis://localhost:6379/0")
PAYMENT_SERVICE_URL = os.getenv("PAYMENT_SERVICE_URL", "http://localhost:8083")


class OrderRequest(BaseModel):
    customer_id: str = Field(min_length=1, max_length=100)
    amount: Decimal = Field(gt=0, max_digits=10, decimal_places=2)
    currency: str = Field(default="USD", min_length=3, max_length=3)
    simulate: str | None = Field(default=None, pattern="^(slow|fail)$")


@asynccontextmanager
async def lifespan(app: FastAPI):
    app.state.pool = await asyncpg.create_pool(DATABASE_URL, min_size=1, max_size=10)
    app.state.cache = redis.from_url(REDIS_URL, decode_responses=True)
    async with app.state.pool.acquire() as connection:
        await connection.execute("""
            CREATE TABLE IF NOT EXISTS demo_orders (
                id UUID PRIMARY KEY,
                idempotency_key TEXT NOT NULL UNIQUE,
                customer_id TEXT NOT NULL,
                amount NUMERIC(10,2) NOT NULL,
                currency CHAR(3) NOT NULL,
                payment_status TEXT NOT NULL,
                payment_id TEXT NOT NULL DEFAULT '',
                created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
            )
        """)
    yield
    await app.state.cache.aclose()
    await app.state.pool.close()


app = FastAPI(title="Sample Order Service", lifespan=lifespan)
app.middleware("http")(record_request)
instrument_app(app)


@app.get("/health/live")
async def live():
    return {"status": "ok", "service": "order-service"}


@app.get("/health/ready")
async def ready(request: Request):
    try:
        async with request.app.state.pool.acquire() as connection:
            await connection.fetchval("SELECT 1")
        await request.app.state.cache.ping()
    except Exception as error:
        logger.exception("readiness_check_failed", extra={"fields": {"error": str(error)}})
        raise HTTPException(status_code=503, detail="database or cache unavailable") from error
    return {"status": "ready", "service": "order-service"}


@app.post("/orders", status_code=201)
async def create_order(payload: OrderRequest, request: Request, idempotency_key: str | None = Header(default=None)):
    order_key = idempotency_key or str(uuid.uuid4())
    order_id = uuid.uuid5(uuid.NAMESPACE_URL, f"sample-order:{order_key}")
    async with request.app.state.pool.acquire() as connection:
        inserted = await connection.fetchrow("""
            INSERT INTO demo_orders (id, idempotency_key, customer_id, amount, currency, payment_status)
            VALUES ($1, $2, $3, $4, $5, 'pending')
            ON CONFLICT (idempotency_key) DO NOTHING
            RETURNING id
        """, order_id, order_key, payload.customer_id, payload.amount, payload.currency.upper())
        if not inserted:
            existing = await connection.fetchrow(
                "SELECT id, customer_id, amount, currency, payment_status, payment_id, created_at "
                "FROM demo_orders WHERE idempotency_key=$1",
                order_key,
            )
            return _order_dict(existing)

    async with httpx.AsyncClient(timeout=5) as client:
        try:
            response = await client.post(f"{PAYMENT_SERVICE_URL}/payments", json={
                "order_id": str(order_id),
                "amount": str(payload.amount),
                "currency": payload.currency.upper(),
                "simulate": payload.simulate,
            })
            response.raise_for_status()
            payment = response.json()
        except httpx.HTTPError as error:
            async with request.app.state.pool.acquire() as connection:
                await connection.execute(
                    "UPDATE demo_orders SET payment_status='failed' WHERE id=$1", order_id
                )
            logger.error("payment_request_failed", extra={"fields": {"order_id": str(order_id), "error": str(error)}})
            raise HTTPException(status_code=502, detail="payment service request failed") from error

    async with request.app.state.pool.acquire() as connection:
        row = await connection.fetchrow("""
            UPDATE demo_orders
            SET payment_status=$2, payment_id=$3
            WHERE id=$1
            RETURNING id, customer_id, amount, currency, payment_status, payment_id, created_at
        """, order_id, payment["status"], payment["payment_id"])
    result = _order_dict(row)
    await request.app.state.cache.set(f"order:{order_id}", json.dumps(result, default=str), ex=60)
    logger.info("order_created", extra={"fields": {"order_id": str(order_id), "payment_status": payment["status"]}})
    if payment["status"] != "succeeded":
        raise HTTPException(status_code=502, detail="payment was declined; order is marked failed")
    return result


@app.get("/orders/{order_id}")
async def get_order(order_id: uuid.UUID, request: Request):
    cached = await request.app.state.cache.get(f"order:{order_id}")
    if cached:
        return json.loads(cached)
    async with request.app.state.pool.acquire() as connection:
        row = await connection.fetchrow("""
            SELECT id, customer_id, amount, currency, payment_status, payment_id, created_at
            FROM demo_orders WHERE id=$1
        """, order_id)
    if not row:
        raise HTTPException(status_code=404, detail="order not found")
    result = _order_dict(row)
    await request.app.state.cache.set(f"order:{order_id}", json.dumps(result, default=str), ex=60)
    return result


def _order_dict(row):
    return {
        "id": str(row["id"]),
        "customer_id": row["customer_id"],
        "amount": str(row["amount"]),
        "currency": row["currency"].strip(),
        "payment_status": row["payment_status"],
        "payment_id": row["payment_id"],
        "created_at": row["created_at"].isoformat(),
    }
