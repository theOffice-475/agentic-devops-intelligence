import asyncio
import json
import logging
import os
from datetime import datetime, timezone

import httpx
from aiokafka import AIOKafkaConsumer, AIOKafkaProducer

KAFKA_BOOTSTRAP_SERVERS = os.getenv("KAFKA_BOOTSTRAP_SERVERS", "kafka:9092")
TELEMETRY_TOPIC = os.getenv("TELEMETRY_TOPIC", "telemetry.detections")
DEAD_LETTER_TOPIC = os.getenv("DEAD_LETTER_TOPIC", "telemetry.detections.dlq")
CONSUMER_GROUP = os.getenv("TELEMETRY_CONSUMER_GROUP", "telemetry-incident-consumer")
API_URL = os.getenv("API_URL", "http://api:8080").rstrip("/")
API_TOKEN = os.getenv("ADMIN_API_TOKEN", "")
MAX_ATTEMPTS = 5

logging.basicConfig(level=logging.INFO, format="%(message)s")
logger = logging.getLogger("telemetry-consumer")


def decode_event(raw_value):
    event = json.loads(raw_value)
    if not isinstance(event, dict):
        raise ValueError("Kafka event must be a JSON object")
    project_id = event.get("project_id")
    detection = event.get("detection")
    if not isinstance(project_id, str) or not project_id:
        raise ValueError("Kafka event must include project_id")
    if not isinstance(detection, dict):
        raise ValueError("Kafka event must include a detection object")
    return project_id, detection, event.get("service_name", "unknown"), event


async def deliver_event(message, client, dead_letter_producer):
    event = None
    last_error = None
    for attempt in range(1, MAX_ATTEMPTS + 1):
        try:
            project_id, detection, service_name, event = decode_event(message.value)
            response = await client.post(
                f"{API_URL}/v1/projects/{project_id}/telemetry-detections",
                json=detection,
                headers={"Authorization": f"Bearer {API_TOKEN}"},
            )
            response.raise_for_status()
            result = response.json()
            logger.info(json.dumps({
                "event": "telemetry_detection_processed",
                "service": service_name,
                "rule": result.get("rule_name"),
                "incident_id": result.get("incident_id"),
                "created": result.get("created"),
                "topic": message.topic,
                "partition": message.partition,
                "offset": message.offset,
                "attempt": attempt,
            }))
            return
        except Exception as error:
            last_error = error
            if attempt == MAX_ATTEMPTS:
                break
            logger.warning(json.dumps({
                "event": "telemetry_delivery_retry",
                "topic": message.topic,
                "partition": message.partition,
                "offset": message.offset,
                "attempt": attempt,
                "error": str(error),
            }))
            await asyncio.sleep(min(2 ** (attempt - 1), 8))

    dead_letter = {
        "source_topic": message.topic,
        "source_partition": message.partition,
        "source_offset": message.offset,
        "failed_at": datetime.now(timezone.utc).isoformat(),
        "attempts": MAX_ATTEMPTS,
        "error": str(last_error)[:1000],
        "event": event,
        "raw_value": message.value.decode("utf-8", errors="replace")[:16000],
    }
    await dead_letter_producer.send_and_wait(
        DEAD_LETTER_TOPIC,
        json.dumps(dead_letter, separators=(",", ":")).encode(),
        key=message.key,
    )
    logger.error(json.dumps({
        "event": "telemetry_detection_dead_lettered",
        "topic": message.topic,
        "partition": message.partition,
        "offset": message.offset,
        "dead_letter_topic": DEAD_LETTER_TOPIC,
        "attempts": MAX_ATTEMPTS,
        "error": str(last_error),
    }))


async def consume():
    if not API_TOKEN:
        raise RuntimeError("ADMIN_API_TOKEN is required by the telemetry consumer")
    consumer = AIOKafkaConsumer(
        TELEMETRY_TOPIC,
        bootstrap_servers=KAFKA_BOOTSTRAP_SERVERS,
        group_id=CONSUMER_GROUP,
        enable_auto_commit=False,
        auto_offset_reset="earliest",
    )
    producer = AIOKafkaProducer(
        bootstrap_servers=KAFKA_BOOTSTRAP_SERVERS,
        enable_idempotence=True,
    )
    async with httpx.AsyncClient(timeout=10) as client:
        await producer.start()
        await consumer.start()
        try:
            logger.info(json.dumps({
                "event": "telemetry_consumer_started",
                "topic": TELEMETRY_TOPIC,
                "dead_letter_topic": DEAD_LETTER_TOPIC,
                "consumer_group": CONSUMER_GROUP,
            }))
            while True:
                message = await consumer.getone()
                while True:
                    try:
                        await deliver_event(message, client, producer)
                        await consumer.commit()
                        break
                    except Exception as error:
                        logger.exception(json.dumps({
                            "event": "telemetry_offset_not_committed",
                            "topic": message.topic,
                            "partition": message.partition,
                            "offset": message.offset,
                            "error": str(error),
                        }))
                        await asyncio.sleep(5)
        finally:
            await consumer.stop()
            await producer.stop()


if __name__ == "__main__":
    asyncio.run(consume())
