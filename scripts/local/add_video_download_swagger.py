#!/usr/bin/env python3
"""Add issue #121 (video download) to swagger.json.

Run from the repo root. Idempotent: re-running makes no changes.

    python3 scripts/local/add_video_download_swagger.py
"""
import collections
import json
import os

P = "api-gateway/docs/swagger.json"


def ordered(*args, **kwargs):
    out = collections.OrderedDict()
    for arg in args:
        if isinstance(arg, dict):
            out.update(arg)
        else:
            key, value = arg
            out[key] = value
    out.update(kwargs)
    return out


def error_response(description):
    return ordered(
        description=description,
        content={
            "application/json": {
                "schema": {"$ref": "#/components/schemas/ErrorResponse"}
            }
        },
    )


def main() -> None:
    with open(P, encoding="utf-8") as fh:
        doc = json.load(fh, object_pairs_hook=collections.OrderedDict)

    schemas = doc["components"]["schemas"]

    # --- VideoObject / UserVideoItem -------------------------------------
    can_download = ordered(
        type="boolean",
        description=(
            "True when the caller may request a download right now: authenticated viewer, "
            "status READY, a generated MP4 artifact exists, and the viewer is the owner or "
            "the owner left allow_download=true. Always false for anonymous callers."
        ),
    )
    allow_download_prop = ordered(
        type="boolean",
        nullable=True,
        description=(
            "Per-video owner switch. Present ONLY for the owner (is_owner=true); omitted "
            "for anonymous and non-owner callers because it is owner configuration."
        ),
    )
    for name in ("VideoObject", "UserVideoItem"):
        schema = schemas[name]
        schema["properties"]["can_download"] = can_download
        schema["properties"]["allow_download"] = allow_download_prop
        required = schema.setdefault("required", [])
        if "can_download" not in required:
            required.append("can_download")

    # --- Self profile / UpdateMe -----------------------------------------
    self_schema = schemas["SelfUserProfile"]
    self_props = self_schema["allOf"][1]["properties"]
    self_props["default_allow_download"] = ordered(
        type="boolean",
        description=(
            "Account default applied to NEW uploads. Existing videos keep their own "
            "allow_download value; change a single video through "
            "PATCH /api/videos/{id}/download-permission."
        ),
    )
    self_required = self_schema["allOf"][1].setdefault("required", [])
    if "default_allow_download" not in self_required:
        self_required.append("default_allow_download")

    update_me = schemas["UpdateMeRequest"]
    update_me["properties"]["default_allow_download"] = ordered(
        type="boolean",
        description=(
            "Default download permission for NEW uploads (issue #121). Omitted = unchanged. "
            "Does not retroactively change existing videos."
        ),
    )

    # --- Download response schemas ---------------------------------------
    schemas["VideoDownloadData"] = ordered(
        type="object",
        description="Response of GET /api/videos/{id}/download.",
        additionalProperties=False,
        properties=ordered(
            video_id=ordered(type="string", format="uuid"),
            download_url=ordered(
                type="string",
                description=(
                    "Short-lived presigned R2 GET. The Content-Disposition attachment "
                    "(sanitized filename) is baked into the signature. Do not cache."
                ),
            ),
            filename=ordered(type="string"),
            size_bytes=ordered(type="integer", format="int64", minimum=0),
            expires_in_seconds=ordered(type="integer", minimum=1),
        ),
        required=[
            "video_id",
            "download_url",
            "filename",
            "size_bytes",
            "expires_in_seconds",
        ],
    )
    schemas["DownloadPermissionRequest"] = ordered(
        type="object",
        description="Body of PATCH /api/videos/{id}/download-permission.",
        additionalProperties=False,
        properties=ordered(allow_download=ordered(type="boolean")),
        required=["allow_download"],
    )
    schemas["DownloadPermissionData"] = ordered(
        type="object",
        description="Response of PATCH /api/videos/{id}/download-permission.",
        additionalProperties=False,
        properties=ordered(
            video_id=ordered(type="string", format="uuid"),
            allow_download=ordered(type="boolean"),
        ),
        required=["video_id", "allow_download"],
    )

    # --- Paths -----------------------------------------------------------
    video_id_param = {"$ref": "#/components/parameters/VideoId"}
    doc["paths"]["/api/videos/{id}/download"] = ordered(
        get=ordered(
            tags=["Videos"],
            operationId="downloadVideo",
            summary="Get a short-lived download URL for the video's MP4 artifact.",
            description=(
                "Authenticated. Reuses the detail visibility rule, then requires the owner's "
                "per-video switch (or ownership) and a completed MP4 artifact. The artifact "
                "is always the worker-produced H.264/AAC faststart MP4; the raw upload and "
                "R2 object keys are never returned or logged. Per-user rate limit: "
                "DOWNLOAD_RATE_LIMIT_PER_HOUR (default 20/hour). "
                "403 DOWNLOAD_DISABLED = visible video, downloads switched off. "
                "409 DOWNLOAD_NOT_READY = visible video without a ready artifact. "
                "404 = missing or not visible (anti-enumeration)."
            ),
            parameters=[video_id_param],
            security=[{"bearerAuth": []}, {"zitadelOAuth": []}],
            responses=ordered(
                ("200", ordered(
                    description="Presigned download URL.",
                    content={"application/json": {"schema": {
                        "$ref": "#/components/schemas/VideoDownloadData"}}},
                )),
                ("400", {"$ref": "#/components/responses/Validation"}),
                ("401", {"$ref": "#/components/responses/Unauthorized"}),
                ("403", error_response("DOWNLOAD_DISABLED: the owner disabled downloads.")),
                ("404", {"$ref": "#/components/responses/NotFound"}),
                ("409", error_response("DOWNLOAD_NOT_READY: no MP4 artifact yet.")),
                ("429", {"$ref": "#/components/responses/RateLimited"}),
                ("500", {"$ref": "#/components/responses/Internal"}),
            ),
        ),
    )
    doc["paths"]["/api/videos/{id}/download-permission"] = ordered(
        patch=ordered(
            tags=["Videos"],
            operationId="updateVideoDownloadPermission",
            summary="Owner-only per-video download switch.",
            description=(
                "Only the video owner may change this. Non-owner and missing/DELETED ids "
                "collapse to 404 so the endpoint cannot be used for enumeration. Does not "
                "affect the account default for future uploads."
            ),
            parameters=[video_id_param],
            security=[{"bearerAuth": []}, {"zitadelOAuth": []}],
            requestBody=ordered(
                required=True,
                content={"application/json": {"schema": {
                    "$ref": "#/components/schemas/DownloadPermissionRequest"}}},
            ),
            responses=ordered(
                ("200", ordered(
                    description="Updated switch.",
                    content={"application/json": {"schema": {
                        "$ref": "#/components/schemas/DownloadPermissionData"}}},
                )),
                ("400", {"$ref": "#/components/responses/Validation"}),
                ("401", {"$ref": "#/components/responses/Unauthorized"}),
                ("404", {"$ref": "#/components/responses/NotFound"}),
                ("500", {"$ref": "#/components/responses/Internal"}),
            ),
        ),
    )

    # --- Error code documentation ----------------------------------------
    err = schemas["ErrorResponse"]["properties"]["error"]["properties"]["code"]
    err["description"] = err["description"].replace(
        "UPLOAD_SIZE_INVALID,",
        "UPLOAD_SIZE_INVALID, DOWNLOAD_DISABLED, DOWNLOAD_NOT_READY,",
    )

    with open(P, "w", encoding="utf-8") as fh:
        json.dump(doc, fh, indent=2, ensure_ascii=False)
        fh.write("\n")
    print(f"updated {P}")


if __name__ == "__main__":
    if not os.path.exists(P):
        raise SystemExit(f"run from repo root; {P} not found")
    main()
