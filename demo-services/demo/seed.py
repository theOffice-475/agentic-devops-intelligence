import json
import os
import time
import urllib.error
import urllib.request
from pathlib import Path

API_URL = os.getenv("API_URL", "http://api:8080").rstrip("/")
API_TOKEN = os.getenv("ADMIN_API_TOKEN", "")
OUTPUT = Path(os.getenv("DEMO_CONFIG_PATH", "/shared/demo.json"))


def api(method, path, body=None):
    data = json.dumps(body).encode() if body is not None else None
    request = urllib.request.Request(
        API_URL + path,
        data=data,
        method=method,
        headers={
            "Authorization": f"Bearer {API_TOKEN}",
            "Content-Type": "application/json",
        },
    )
    with urllib.request.urlopen(request, timeout=5) as response:
        return json.load(response)


def wait_for_api():
    for attempt in range(30):
        try:
            api("GET", "/v1/organizations")
            return
        except Exception:
            if attempt == 29:
                raise
            time.sleep(2)


def ensure_organization():
    organizations = api("GET", "/v1/organizations")
    organization = next((item for item in organizations if item["slug"] == "sample-store"), None)
    if organization:
        return organization
    return api("POST", "/v1/organizations", {
        "name": "Sample Store",
        "slug": "sample-store",
    })


def ensure_project(organization_id):
    projects = api("GET", f"/v1/organizations/{organization_id}/projects")
    project = next((item for item in projects if item["slug"] == "sample-store-demo"), None)
    if project:
        return project
    return api("POST", f"/v1/organizations/{organization_id}/projects", {
        "name": "Sample Store Demo",
        "slug": "sample-store-demo",
    })


def ensure_services(project_id):
    services = api("GET", f"/v1/projects/{project_id}/services")
    by_slug = {service["slug"]: service for service in services}
    for slug, name in (("order-service", "Order Service"), ("payment-service", "Payment Service")):
        if slug not in by_slug:
            by_slug[slug] = api("POST", f"/v1/projects/{project_id}/services", {
                "name": name,
                "slug": slug,
                "description": f"Sample e-commerce {name.lower()} instrumented with OpenTelemetry.",
                "owner": "demo-team",
            })
    return by_slug


def main():
    if not API_TOKEN:
        raise RuntimeError("ADMIN_API_TOKEN is required to seed the sample project")
    wait_for_api()
    organization = ensure_organization()
    project = ensure_project(organization["id"])
    services = ensure_services(project["id"])
    config = {
        "organization_id": organization["id"],
        "project_id": project["id"],
        "services": {
            "order-service": services["order-service"]["id"],
            "payment-service": services["payment-service"]["id"],
        },
    }
    OUTPUT.parent.mkdir(parents=True, exist_ok=True)
    OUTPUT.write_text(json.dumps(config, indent=2))
    print(json.dumps({"status": "seeded", **config}))


if __name__ == "__main__":
    main()
