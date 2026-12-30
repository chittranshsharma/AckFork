"""A second opinion on small histories, written from docs/history-format.md.

It tries every order of the attempts, checks each against the clock and then
walks through it with one seat and a table of saved answers. Nothing is pruned
or shared with either checker, so it is slow and only takes a few attempts.
"""

import itertools
import json
import sys

FINAL = {"confirmed", "occupied", "conflict", "free", "owned"}


def attempts(history):
    calls = {}
    for line in history.splitlines():
        row = json.loads(line)
        if row["type"] == "invoke":
            calls[row["attempt"]] = {**row, "start": row["ord"], "end": None, "saw": None}
        elif row["type"] == "observe" and row["result"] in FINAL:
            call = calls[row["attempt"]]
            if call["saw"]:
                return None  # one attempt answered twice is outside this check
            call["end"], call["saw"] = row["ord"], row
    # An unanswered read tells nothing and changes nothing.
    return [c for c in calls.values() if c["op"] == "reserve" or c["saw"]]


def explains(order):
    owner, saved, receipts = None, {}, {}
    for call in order:
        saw = call["saw"]
        if call["op"] == "read":
            if saw["result"] != ("owned" if owner else "free") or owner and saw["owner"] != owner:
                return False
            continue
        request, buyer = call["request"], call["buyer"]
        if request not in saved:
            saved[request] = (buyer, "occupied" if owner else "confirmed")
            owner = owner or buyer
        first, answer = saved[request]
        if first != buyer:
            answer = "conflict"
        if saw is None:
            continue
        if saw["result"] != answer:
            return False
        if answer == "confirmed":
            if saw["owner"] != buyer or receipts.setdefault(request, saw["receipt"]) != saw["receipt"]:
                return False
        if answer == "occupied" and saw.get("owner") and saw["owner"] != owner:
            return False
    return True


def possible(calls):
    for order in itertools.permutations(calls):
        # Nobody may be placed after a call that began when it was already over.
        in_time = all(
            later["end"] is None or later["end"] > earlier["start"]
            for i, earlier in enumerate(order)
            for later in order[i + 1 :]
        )
        # An unanswered claim that never happened is the same as one that happened last.
        if in_time and explains(order):
            return True
    return False


for line in sys.stdin:
    ask = json.loads(line)
    calls = attempts(ask["history"])
    if calls is None or len(calls) > 7:
        verdict = "skipped"
    else:
        verdict = "legal" if possible(calls) else "violated"
    print(json.dumps({"id": ask["id"], "verdict": verdict}), flush=True)
