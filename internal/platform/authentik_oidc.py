# Copyright 2026 Kosm contributors
# ruff: noqa: INP001
"""Reconcile the Kosm Argo CD OAuth client inside the Authentik server."""

import hmac
import http.client
import json
import os
import sys
from collections.abc import Iterable, Iterator
from typing import Any

MAX_PAGES = 30
PAGINATION_LIMIT = "pagination limit"
AMBIGUOUS_RESOURCE = "ambiguous resource"
UNSUPPORTED_GROUPS_MAPPING = "unsupported groups mapping"
DEFAULT_SIGNING_CERTIFICATE_MISSING = "default signing certificate missing"
SLUG = "argocd"
NAME = "kosm-argocd"


def api(
    method: str, path: str, payload: dict[str, Any] | None = None
) -> dict[str, Any]:
    """Call the colocated Authentik API without following redirects."""
    connection = http.client.HTTPConnection("127.0.0.1", 9000, timeout=15)
    try:
        connection.request(
            method,
            "/api/v3/" + path,
            body=json.dumps(payload).encode() if payload is not None else None,
            headers={
                "Authorization": "Bearer " + os.environ["AUTHENTIK_BOOTSTRAP_TOKEN"],
                "Content-Type": "application/json",
            },
        )
        response = connection.getresponse()
        if response.status not in range(200, 300):
            error = "authentik API request failed"
            raise ValueError(error)
        body = response.read()
        return json.loads(body) if body else {}
    finally:
        connection.close()


def rows(path: str) -> Iterator[dict[str, Any]]:
    """Read the complete result set without following network URLs."""
    page = 1
    while page <= MAX_PAGES:
        delimiter = "&" if "?" in path else "?"
        result = api("GET", f"{path}{delimiter}page_size=100&page={page}")
        yield from result["results"]
        if not result["pagination"]["next"]:
            return
        page += 1
    raise ValueError(PAGINATION_LIMIT)


def unique(
    items: Iterable[dict[str, Any]], key: str, value: str
) -> dict[str, Any] | None:
    """Find a single matching API resource."""
    matching = [item for item in items if item.get(key) == value]
    if len(matching) > 1:
        raise ValueError(AMBIGUOUS_RESOURCE)
    return matching[0] if matching else None


def provider_settings(client: dict[str, Any]) -> dict[str, Any]:
    """Build the confidential application provider with standard OIDC scopes."""
    flows = {row["slug"]: row["pk"] for row in rows("flows/instances/")}
    scopes = {
        row["scope_name"]: row for row in rows("propertymappings/provider/scope/")
    }
    expression = (
        'return {"groups": [group.name for group in request.user.ak_groups.all()]}'
    )
    groups = scopes.get("groups")
    if groups is None:
        groups = api(
            "POST",
            "propertymappings/provider/scope/",
            {"name": "Kosm groups", "scope_name": "groups", "expression": expression},
        )
    elif groups["expression"] != expression:
        raise ValueError(UNSUPPORTED_GROUPS_MAPPING)
    signing_key = unique(
        rows("crypto/certificatekeypairs/"), "name", "authentik Self-signed Certificate"
    )
    if signing_key is None:
        raise ValueError(DEFAULT_SIGNING_CERTIFICATE_MISSING)
    return {
        "name": NAME,
        "client_type": "confidential",
        "client_id": client["clientId"],
        "client_secret": client["clientSecret"],
        "grant_types": ["authorization_code", "refresh_token"],
        "authentication_flow": flows["default-authentication-flow"],
        "authorization_flow": flows["default-provider-authorization-explicit-consent"],
        "invalidation_flow": flows["default-provider-invalidation-flow"],
        "property_mappings": [
            scopes[name]["pk"]
            for name in ("openid", "profile", "email", "offline_access")
        ]
        + [groups["pk"]],
        "signing_key": signing_key["pk"],
        "redirect_uris": [{"matching_mode": "strict", "url": client["callback"]}],
        "include_claims_in_id_token": True,
        "sub_mode": "hashed_user_id",
        "access_token_validity": "minutes=5",
        "refresh_token_validity": "hours=8",
    }


def existing_provider_issue(provider: dict[str, Any], client: dict[str, Any]) -> str:
    """Check that adopting the client would leave its existing credentials intact."""
    if provider.get("client_type") != "confidential":
        return "existing provider is not confidential"
    callbacks = provider.get("redirect_uris", [])
    if not any(
        row == {"matching_mode": "strict", "url": client["callback"]}
        for row in callbacks
    ):
        return "existing provider has a different callback"
    actual = provider.get("client_secret")
    if (
        isinstance(actual, str)
        and actual
        and set(actual) != {"*"}
        and not hmac.compare_digest(actual, client["clientSecret"])
    ):
        return "existing client credential differs"
    return ""


def reconcile(client: dict[str, Any]) -> dict[str, Any]:
    """Adopt a matching provider or create it without replacing an existing identity."""
    providers = list(rows("providers/oauth2/"))
    provider = unique(providers, "client_id", client["clientId"])
    named = unique(providers, "name", NAME)
    app = unique(rows("core/applications/?superuser_full_list=true"), "slug", SLUG)
    if named and named != provider:
        return {"ok": False, "stage": "provider name belongs to another client"}
    if app and (provider is None or app.get("provider") != provider["pk"]):
        return {
            "ok": False,
            "stage": "existing application belongs to another provider",
        }
    if client["inspect"]:
        return {"ok": True, "exists": provider is not None}
    if provider:
        issue = existing_provider_issue(provider, client)
        if issue:
            return {"ok": False, "stage": issue}
    else:
        provider = api("POST", "providers/oauth2/", provider_settings(client))
    if app is None:
        api(
            "POST",
            "core/applications/",
            {
                "name": "Argo CD",
                "slug": SLUG,
                "provider": provider["pk"],
                "meta_launch_url": client["callback"].removesuffix("/auth/callback")
                + "/",
            },
        )
    return {"ok": True, "exists": True}


def main() -> None:
    """Report only a fixed status and never API bodies or credentials."""
    try:
        result = reconcile(json.load(sys.stdin))
    except (ValueError, KeyError, TypeError, OSError, http.client.HTTPException):
        result = {
            "ok": False,
            "stage": "could not query or configure the Authentik API",
        }
    sys.stdout.write(json.dumps(result) + "\n")


if __name__ == "__main__":
    main()
