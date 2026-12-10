#!/usr/bin/env python3
"""Add the FYP (For-You feed) surface to swagger.json.

Run from the repo root. Idempotent: re-running makes no changes.

    python3 scripts/local/add_fyp_swagger.py
"""
import collections
import json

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


def main() -> None:
    with open(P, encoding="utf-8") as fh:
        doc = json.load(fh, object_pairs_hook=collections.OrderedDict)

    params = doc["components"]["parameters"]
    schemas = doc["components"]["schemas"]

    params["ForYouLimit"] = ordered(
        name="limit",
        **{
            "in": "query",
            "required": False,
            "description": "Page size (1-20). Default 10. Values above 20 are capped.",
            "schema": ordered(type="integer", default=10, minimum=1, maximum=20),
        },
    )
    params["ForYouCursor"] = ordered(
        name="cursor",
        **{
            "in": "query",
            "required": False,
            "description": (
                "Opaque cursor from the previous response's pagination.next_cursor. "
                "It freezes the offset, ranking seed, and as_of clock for the session; "
                "do not synthesise one by hand."
            ),
            "schema": ordered(type="string"),
        },
    )

    schemas["TrackViewRequest"] = ordered(
        type="object",
        description=(
            "Optional view telemetry for the For-You feed. One view is always "
            "counted and one video_view_events row is written per view; this body "
            "only adds the optional watch_time_ms/completed signals. The body may "
            "be omitted entirely."
        ),
        additionalProperties=False,
        properties=ordered(
            watch_time_ms=ordered(
                type="integer",
                minimum=0,
                maximum=86400000,
                description="Watch duration in milliseconds (0..24h).",
            ),
            completed=ordered(
                type="boolean",
                description="True when the viewer finished the video.",
            ),
        ),
    )

    doc["paths"]["/api/feed/for-you"] = ordered(
        get=ordered(
            tags=["Videos"],
            operationId="getForYouFeed",
            summary=(
                "For-You feed: request-time personalised ranking of the same visible "
                "READY videos as /api/feed/home."
            ),
            description=(
                "Auth OPTIONAL. Anonymous callers are ranked by popularity + freshness "
                "+ deterministic jitter. A logged-in viewer additionally gets topic "
                "affinity from their likes/views, author affinity, and a seen penalty. "
                "Ranking is computed in the existing Postgres request path; no Redis, "
                "worker, or precomputed affinity table. The chronological home feed is "
                "unchanged."
            ),
            parameters=[
                {"$ref": "#/components/parameters/ForYouLimit"},
                {"$ref": "#/components/parameters/ForYouCursor"},
            ],
            responses=ordered(
                **{
                    "200": ordered(
                        description="Page envelope: data = [VideoObject] ranked by score.",
                        content={
                            "application/json": {
                                "schema": {"$ref": "#/components/schemas/PageEnvelope"}
                            }
                        },
                    ),
                    "400": {"$ref": "#/components/responses/Validation"},
                    "401": {"$ref": "#/components/responses/Unauthorized"},
                }
            ),
        )
    )

    view = doc["paths"]["/api/videos/{id}/view"]["post"]
    view["description"] = (
        "Increments views_count and (optional body) records watch telemetry in "
        "video_view_events so the For-You ranking sees the interaction immediately."
    )
    view["requestBody"] = ordered(
        required=False,
        content={
            "application/json": {
                "schema": {"$ref": "#/components/schemas/TrackViewRequest"}
            }
        },
    )
    view["responses"]["400"] = {"$ref": "#/components/responses/Validation"}

    with open(P, "w", encoding="utf-8") as fh:
        json.dump(doc, fh, indent=2, ensure_ascii=False)
        fh.write("\n")


if __name__ == "__main__":
    main()
