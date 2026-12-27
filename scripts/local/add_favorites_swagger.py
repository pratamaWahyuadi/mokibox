#!/usr/bin/env python3
"""Add issue #65 (saved videos) to swagger.json. Idempotent.

    python3 scripts/local/add_favorites_swagger.py   # from the repo root
"""
import json

P = "api-gateway/docs/swagger.json"
ERR = "#/components/responses/"


def op(op_id, summary, not_found):
    responses = {
        "204": {"description": "Done. Repeating the call gives the same result."},
        "401": {"$ref": ERR + "Unauthorized"},
    }
    if not_found:
        responses["404"] = {"$ref": ERR + "NotFound"}
    return {
        "tags": ["Social"],
        "operationId": op_id,
        "summary": summary,
        "parameters": [{"$ref": "#/components/parameters/VideoId"}],
        "responses": responses,
    }


with open(P, encoding="utf-8") as fh:
    doc = json.load(fh)

schemas = doc["components"]["schemas"]
video = schemas["VideoObject"]
video["properties"]["saved_by_me"] = {
    "type": "boolean",
    "description": "True when the caller saved this video. Always false for anonymous callers.",
}
if "saved_by_me" not in video["required"]:
    video["required"].append("saved_by_me")

item = schemas["UserVideoItem"]
item["properties"]["saved_by_me"] = dict(item["properties"]["liked_by_me"])
if "liked_by_me" in item.get("required", []) and "saved_by_me" not in item["required"]:
    item["required"].append("saved_by_me")

doc["paths"]["/api/videos/{id}/save"] = {
    "post": op("saveVideo", "Save (bookmark) a video. Idempotent; 404 when the video is not visible to the caller.", True),
    "delete": op("unsaveVideo", "Remove a video from the saved list. Idempotent.", False),
}
doc["paths"]["/api/me/saved"] = {
    "get": {
        "tags": ["Social"],
        "operationId": "listSavedVideos",
        "summary": "The caller's saved videos, most recently saved first.",
        "description": "Only videos the caller can still watch are listed: READY, active owner, "
                       "and public, own, or followed account.",
        "parameters": [{"$ref": "#/components/parameters/Limit"}, {"$ref": "#/components/parameters/Cursor"}],
        "responses": {
            "200": {
                "description": "Page envelope: data = [VideoObject]",
                "content": {"application/json": {"schema": {"$ref": "#/components/schemas/HashtagVideosPage"}}},
            },
            "400": {"$ref": ERR + "Validation"},
            "401": {"$ref": ERR + "Unauthorized"},
        },
    }
}

with open(P, "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2, ensure_ascii=False)
    fh.write("\n")
