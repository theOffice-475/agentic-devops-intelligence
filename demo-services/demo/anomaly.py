import math

import numpy as np
from sklearn.ensemble import IsolationForest

FEATURE_NAMES = (
    "request_rate",
    "error_rate",
    "p95_latency_seconds",
    "cpu_percent",
    "memory_bytes",
)
MIN_TRAINING_SAMPLES = 30


def score_latest(rows):
    if len(rows) < MIN_TRAINING_SAMPLES:
        return None
    values = np.asarray(rows, dtype=float)
    if values.ndim != 2 or values.shape[1] != len(FEATURE_NAMES):
        raise ValueError(f"Expected rows with {len(FEATURE_NAMES)} features")
    if not np.isfinite(values).all():
        raise ValueError("Anomaly input contains non-finite metric values")

    model = IsolationForest(
        contamination=0.05,
        n_estimators=100,
        random_state=42,
        n_jobs=1,
    )
    model.fit(values[:-1])
    is_anomaly = int(model.predict(values[-1:])[0]) == -1
    score = -float(model.decision_function(values[-1:])[0])
    if not math.isfinite(score):
        raise ValueError("Isolation Forest returned a non-finite anomaly score")
    return {
        "is_anomaly": is_anomaly,
        "anomaly_score": score,
        "training_samples": len(values) - 1,
        "features": dict(zip(FEATURE_NAMES, values[-1].tolist())),
    }
