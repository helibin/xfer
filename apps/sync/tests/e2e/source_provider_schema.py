#!/usr/bin/env python3
"""Run with uv --with jsonschema==4.26.0 --with pyyaml==6.0.3."""
import copy
import json
from pathlib import Path

import jsonschema
import yaml

root = Path(__file__).resolve().parents[2]
schema = json.loads((root / "contracts/config.schema.json").read_text())
jsonschema.Draft202012Validator.check_schema(schema)
validator = jsonschema.Draft202012Validator(schema)
example = yaml.safe_load((root / "deploy/config.example.yaml").read_text())
validator.validate(example)
provider_only = copy.deepcopy(example)
source = provider_only["SOURCES"][0]
source.pop("WEBHOOK_TOKEN_ENV")
source["PROVIDERS"][0]["WEBHOOK_TOKEN_ENV"] = "ZOT_TOKEN"
source["PROVIDERS"][1]["WEBHOOK_TOKEN_ENV"] = "HARBOR_TOKEN"
validator.validate(provider_only)
for typ in (None, "zot", "harbor"):
    legacy = copy.deepcopy(example)
    source = legacy["SOURCES"][0]
    source.pop("PROVIDERS")
    if typ:
        source["TYPE"] = typ
    validator.validate(legacy)
for kind in ("no effective reference", "harbor event field", "legacy mixing", "empty override"):
    broken = copy.deepcopy(provider_only if kind == "no effective reference" else example)
    source = broken["SOURCES"][0]
    if kind == "no effective reference":
        source["PROVIDERS"][0].pop("WEBHOOK_TOKEN_ENV")
    elif kind == "harbor event field":
        source["PROVIDERS"][1]["EVENT_SOURCE"] = ""
    elif kind == "legacy mixing":
        source["TYPE"] = "zot"
    else:
        source["PROVIDERS"][0]["WEBHOOK_TOKEN_ENV"] = ""
    assert not validator.is_valid(broken), kind
print("PASS draft202012 schema, complete YAML example, provider-only tokens, 3 legacy forms, 4 invalid configurations")
