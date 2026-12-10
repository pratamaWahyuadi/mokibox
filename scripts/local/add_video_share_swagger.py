#!/usr/bin/env python3
"""Add issue #120 (public video share / Open Graph) to swagger.json.

Run from the repo root. Idempotent: re-running makes no changes.

    python3 scripts/local/add_video_share_swagger.py
"""
import collections
import json
import os

P = "api-gateway/docs/swagger.json"


def main() -> None:
    with open(P, encoding="utf-8") as fh:
        doc = json.load(fh, object_pairs_hook=collections.OrderedDict)

    tags = doc.setdefault("tags", [])
    if not any(t.get("name") == "Share" for t in tags):
        tags.append(collections.OrderedDict([
            ("name", "Share"),
            ("description", "Anonymous Open Graph share surface (/v/:id). Not part of the JSON API envelope."),
        ]))

    schema = doc["components"]["schemas"]["VideoObject"]
    props = schema["properties"]

    props["share_url"] = collections.OrderedDict([
        ("type", "string"),
        ("nullable", True),
        ("description", "Canonical public share URL (PUBLIC_WEB_URL/v/<id>). "
                        "Always present for READY videos owned by a non-private account; "
                        "null for private-owner or non-READY videos. Never derived from the request Host header."),
    ])
    props["retry_count"] = collections.OrderedDict([
        ("type", "integer"),
        ("minimum", 0),
        ("description", "Internal transcode retry counter. Owner-only: omitted for anonymous callers and non-owners."),
    ])

    required = schema.setdefault("required", [])
    if "retry_count" in required:
        required.remove("retry_count")
    if "share_url" not in required:
        required.append("share_url")

    detail = doc["paths"]["/api/videos/{id}"]["get"]
    detail["summary"] = "Full VideoObject for a video (auth OPTIONAL)."
    detail["description"] = (
        "Auth is OPTIONAL: anonymous callers see READY videos owned by an active, non-private "
        "account; liked_by_me/is_owner are false and retry_count is omitted. A valid Bearer token "
        "keeps the old rules (owner: any status; non-owner: READY + active owner, and a private "
        "owner requires follow). All failures collapse to 404 (anti-enumeration). Anonymous "
        "successes carry Cache-Control: public, max-age=60 + Vary: Authorization; authenticated "
        "responses are private, no-store."
    )
    detail["security"] = [{}, {"bearerAuth": []}, {"zitadelOAuth": []}]

    share_page = collections.OrderedDict([
        ("get", collections.OrderedDict([
            ("tags", ["Share"]),
            ("operationId", "getVideoSharePage"),
            ("summary", "Crawler-friendly Open Graph HTML for a public video."),
            ("description",
             "Anonymous. Serves escaped og:*/twitter:* metadata with a canonical link for READY "
             "videos owned by an active, non-private account. Private, inactive, non-READY, and "
             "unknown ids return 404 without metadata. Humans are handed off to PUBLIC_APP_URL "
             "via JavaScript when configured. Cache-Control: public, max-age=60 on success; "
             "no-store on 404."),
            ("parameters", [{"$ref": "#/components/parameters/VideoId"}]),
            ("security", [{}]),
            ("responses", collections.OrderedDict([
                ("200", collections.OrderedDict([
                    ("description", "Open Graph HTML page."),
                    ("content", {"text/html": {"schema": {"type": "string"}}}),
                ])),
                ("404", {"description": "Video is missing or not publicly shareable. No metadata is returned."}),
            ])),
        ])),
    ])
    share_thumb = collections.OrderedDict([
        ("get", collections.OrderedDict([
            ("tags", ["Share"]),
            ("operationId", "getVideoShareThumbnail"),
            ("summary", "Stable thumbnail for the Open Graph preview."),
            ("description",
             "Anonymous. Streams the JPEG thumbnail through the gateway so crawler caches never "
             "see an expiring R2 signature. Same visibility rule as /v/:id. "
             "Cache-Control: public, max-age=3600 (not immutable) with a strong ETag."),
            ("parameters", [{"$ref": "#/components/parameters/VideoId"}]),
            ("security", [{}]),
            ("responses", collections.OrderedDict([
                ("200", collections.OrderedDict([
                    ("description", "Thumbnail bytes."),
                    ("content", {"image/jpeg": {"schema": {"type": "string", "format": "binary"}}}),
                ])),
                ("404", {"description": "Video is missing, not publicly shareable, or has no thumbnail."}),
            ])),
        ])),
    ])
    doc["paths"]["/v/{id}"] = share_page
    doc["paths"]["/v/{id}/thumbnail"] = share_thumb

    with open(P, "w", encoding="utf-8") as fh:
        json.dump(doc, fh, indent=2, ensure_ascii=False)
        fh.write("\n")
    print(f"updated {P}")


if __name__ == "__main__":
    if not os.path.exists(P):
        raise SystemExit(f"run from repo root; {P} not found")
    main()
