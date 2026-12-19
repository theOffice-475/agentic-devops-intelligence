import asyncio
import json
import os
import time

import httpx


async def check_http(client, url):
    response = await client.get(url)
    response.raise_for_status()


async def check_tcp(target):
    host, separator, raw_port = target.rpartition(":")
    if not separator or not host:
        raise ValueError(f"TCP dependency must be host:port: {target}")
    _reader, writer = await asyncio.wait_for(
        asyncio.open_connection(host, int(raw_port)),
        timeout=3,
    )
    writer.close()
    await writer.wait_closed()


async def wait_for_dependencies():
    http_targets = [
        target.strip()
        for target in os.getenv(
            "WAIT_FOR_HTTP_URLS",
            "http://prometheus:9090/-/ready,http://loki:3100/ready,"
            "http://tempo:3200/ready,http://otel-collector:13133/",
        ).split(",")
        if target.strip()
    ]
    tcp_targets = [
        target.strip()
        for target in os.getenv("WAIT_FOR_TCP_TARGETS", "kafka:9092").split(",")
        if target.strip()
    ]
    timeout_seconds = int(os.getenv("WAIT_FOR_TIMEOUT_SECONDS", "300"))
    deadline = time.monotonic() + timeout_seconds

    async with httpx.AsyncClient(timeout=3) as client:
        while True:
            checks = [
                (target, check_http(client, target))
                for target in http_targets
            ] + [
                (target, check_tcp(target))
                for target in tcp_targets
            ]
            results = await asyncio.gather(
                *(check for _, check in checks),
                return_exceptions=True,
            )
            pending = [
                target
                for (target, _), result in zip(checks, results)
                if isinstance(result, Exception)
            ]
            if not pending:
                print(json.dumps({"event": "telemetry_dependencies_ready"}))
                return
            if time.monotonic() >= deadline:
                raise TimeoutError(
                    f"Timed out waiting for telemetry dependencies: {', '.join(pending)}"
                )
            print(json.dumps({
                "event": "waiting_for_telemetry_dependencies",
                "pending": pending,
            }))
            await asyncio.sleep(3)


if __name__ == "__main__":
    asyncio.run(wait_for_dependencies())
