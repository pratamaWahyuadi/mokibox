#!/usr/bin/env python3
"""Regenerate the LiveStream replay URL in api-gateway/docs/swagger.json.

The spec is JSON, so it is generated from this script rather than edited by
hand. Running the script twice is a no-op.
"""
import collections
import json

P = "api-gateway/docs/swagger.json"
with open(P, encoding="utf-8") as f:
    doc = json.load(f, object_pairs_hook=collections.OrderedDict)

stream = doc["components"]["schemas"]["LiveStream"]
props = stream["properties"]
props["replay_url"] = collections.OrderedDict([
    ("type", "string"),
    ("format", "uri"),
    ("description", "MediaMTX recording list for this path; pick a start/duration span and request the MP4 from /playback/get."),
])

with open(P, "w", encoding="utf-8") as f:
    json.dump(doc, f, indent=2, ensure_ascii=False)
    f.write("\n")
