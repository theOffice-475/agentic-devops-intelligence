import asyncio
import os
import uuid
from contextlib import asynccontextmanager
from decimal import Decimal

import asyncpg
from fastapi import FastAPI, HTTPException, Request
from pydantic import BaseModel, Field

from demo.observability import instrument_app, logger, record_request

DATABASE_URL = os.getenv("DATABASE_URL", "postgresql://project:project@localhost:5432/project_one")


class PaymentRequest(BaseModel):
    order_id: uuid.UUID
    amount: Decimal = Field(gt=0, max_digits=10, decimal_places=2)
    currency: str = Field(min_length=3, max_length=3)
    simulate: str | None = Field(default=None, pattern="^(slow|fail)$")


@asynccontextmanager
async def lifespan(app: FastAPI):
    app.state.pool = await asyncpg.create_pool(DATABASE_URL, min_size=1, max_size=10)
    async with app.state.pool.acquire() as connection:
        await connection.execute("""
            CREATE TABLE IF NOT EXISTS demo_payments (
                id UUID PRIMARY KEY,
                order_id UUID NOT NULL UNIQUE,
                amount NUMERIC(10,2) NOT NULL,
                currency CHAR(3) NOT NULL,
                status TEXT NOT NULL,
                created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
            )
        """)
    yield
    await app.state.pool.close()


app = FastAPI(title="Sample Payment Service (simulated)", lifespan=lifespan)
app.middleware("http")(record_request)
instrument_app(app)


@app.get("/health/live")
async def live():
    return {"status": "ok", "service": "payment-service"}


@app.get("/health/ready")
async def ready(request: Request):
    try:
        async with request.app.state.pool.acquire() as connection:
            await connection.fetchval("SELECT 1")
    except Exception as error:
        logger.exception("readiness_check_failed", extra={"fields": {"error": str(error)}})
        raise HTTPException(status_code=503, detail="database unavailable") from error
    return {"status": "ready", "service": "payment-service"}


@app.post("/payments")
async def create_payment(payload: PaymentRequest, request: Request):
    async with request.app.state.pool.acquire() as connection:
        existing = await connection.fetchrow("""
            SELECT id, order_id, amount, currency, status FROM demo_payments WHERE order_id=$1
        """, payload.order_id)
        if existing:
            return _payment_dict(existing)
        if payload.simulate == "slow":
            await asyncio.sleep(2)
        status = "failed" if payload.simulate == "fail" else "succeeded"
        row = await connection.fetchrow("""
            INSERT INTO demo_payments (id, order_id, amount, currency, status)
            VALUES ($1, $2, $3, $4, $5)
            ON CONFLICT (order_id) DO UPDATE SET order_id=EXCLUDED.order_id
            RETURNING id, order_id, amount, currency, status
        """, uuid.uuid4(), payload.order_id, payload.amount, payload.currency.upper(), status)
    result = _payment_dict(row)
    logger.info("payment_processed", extra={"fields": {"order_id": str(payload.order_id), "status": status}})
    if status == "failed":
        raise HTTPException(status_code=503, detail="simulated payment failure")
    return result


def _payment_dict(row):
    return {
        "payment_id": str(row["id"]),
        "order_id": str(row["order_id"]),
        "amount": str(row["amount"]),
        "currency": row["currency"].strip(),
        "status": row["status"],
    }
