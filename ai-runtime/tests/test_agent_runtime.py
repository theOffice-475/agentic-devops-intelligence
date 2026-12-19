from fastapi.testclient import TestClient

from app.main import TOOL_SEQUENCE, app


client = TestClient(app)
context = {
    "incident": {
        "id": "incident-1",
        "title": "Database connection timeout",
        "severity": "high",
        "status": "open",
    },
    "recent_deployments": [{"id": "deployment-1", "status": "succeeded"}],
    "similar_incidents": [{"id": "incident-2"}],
    "runbook_recommendations": [{"id": "runbook-1"}],
    "related_documents": [],
    "evidence": [{"id": "evidence-1"}],
}


def request_body(max_steps: int = 6) -> dict:
    return {
        "run_id": "00000000-0000-0000-0000-000000000001",
        "incident_id": "00000000-0000-0000-0000-000000000002",
        "max_steps": max_steps,
        "timeout_seconds": 10,
        "allowed_tools": list(TOOL_SEQUENCE),
        "context": context,
    }


def test_agent_run_requires_internal_token(monkeypatch) -> None:
    monkeypatch.setenv("AGENT_RUNTIME_TOKEN", "test-token")
    response = client.post("/internal/agent-runs", json=request_body())
    assert response.status_code == 401


def test_agent_run_is_bounded_and_returns_evidence_references(monkeypatch) -> None:
    monkeypatch.setenv("AGENT_RUNTIME_TOKEN", "test-token")
    response = client.post(
        "/internal/agent-runs",
        json=request_body(),
        headers={"X-Agent-Internal-Token": "test-token"},
    )

    assert response.status_code == 200
    result = response.json()
    assert result["status"] == "completed"
    assert len(result["steps"]) <= 6
    assert result["result"]["source_ids"] == [
        "deployment-1",
        "incident-2",
        "runbook-1",
        "evidence-1",
    ]


def test_step_budget_is_respected_and_report_notes_skipped_tools(monkeypatch) -> None:
    monkeypatch.setenv("AGENT_RUNTIME_TOKEN", "test-token")
    response = client.post(
        "/internal/agent-runs",
        json=request_body(max_steps=2),
        headers={"X-Agent-Internal-Token": "test-token"},
    )

    assert response.status_code == 200
    result = response.json()
    assert [step["tool_name"] for step in result["steps"]] == [
        "extract_incident_facts",
        "compose_report",
    ]
    assert any("was not run because of the step budget" in item for item in result["result"]["observations"])


def test_langgraph_report_cites_correlated_telemetry_without_claiming_root_cause(monkeypatch) -> None:
    monkeypatch.setenv("AGENT_RUNTIME_TOKEN", "test-token")
    request_context = {
        **context,
        "evidence": [{
            "id": "metric-evidence-1",
            "evidence_type": "metric",
            "title": "order-service telemetry anomaly",
            "snippet": "Isolation Forest flagged an unusual request window.",
            "source_uri": "prometheus://telemetry-rule",
            "metadata": {
                "rule_name": "isolation_forest_anomaly",
                "observed_value": 0.12,
                "threshold": 0.0,
                "details": {
                    "algorithm": "IsolationForest",
                    "anomaly_score": 0.12,
                    "training_samples": 48,
                    "features": {"p95_latency_seconds": 4.7},
                    "correlation": {
                        "interpretation": "Temporal overlap does not establish cause.",
                        "logs": {"entries": [{"trace_id": "trace-1", "line": "slow order request"}]},
                        "traces": {"traces": [{"trace_id": "trace-1", "duration_ms": 4100}]},
                    },
                },
            },
        }],
    }
    request = request_body()
    request["context"] = request_context

    response = client.post(
        "/internal/agent-runs",
        json=request,
        headers={"X-Agent-Internal-Token": "test-token"},
    )

    assert response.status_code == 200
    result = response.json()["result"]
    assert result["root_cause_conclusion"] == "undetermined"
    assert result["source_ids"] == [
        "deployment-1",
        "incident-2",
        "runbook-1",
        "metric-evidence-1",
    ]
    assert result["telemetry_findings"][0]["correlated_log_count"] == 1
    assert result["telemetry_findings"][0]["correlated_trace_count"] == 1
    assert result["telemetry_findings"][0]["correlated_logs"][0]["trace_id"] == "trace-1"
    assert result["telemetry_findings"][0]["correlated_traces"][0]["trace_id"] == "trace-1"
    assert result["hypotheses"][0]["confidence"] == "low"
    assert "not causal proof" in result["hypotheses"][0]["summary"]
