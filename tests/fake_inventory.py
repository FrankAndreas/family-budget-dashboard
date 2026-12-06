"""A stand-in for the household inventory in the backend tests: records each call and answers what a test sets.
Invented things only: the repository is public."""

import json
import urllib.parse


class FakeInventory:
    def __init__(self):
        self.calls: list[tuple[str, dict[str, str], dict[str, str]]] = []  # url, headers, query
        self.answer: dict = {"visible": [], "hidden": 0}
        self.status = 200
        self.error: Exception | None = None

    def __call__(self, url: str, headers: dict[str, str]) -> tuple[int, bytes, str]:
        query = dict(urllib.parse.parse_qsl(urllib.parse.urlsplit(url).query))
        self.calls.append((url, headers, query))
        if self.error:
            raise self.error
        return self.status, json.dumps(self.answer).encode(), "application/json"
