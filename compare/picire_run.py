"""Lets an unmodified picire search over action IDs that AckFork judges.

One JSON line per message. AckFork sends a case, picire's proposals go back one
at a time, and AckFork answers each. Only this file is ours: the search, its
order, its splitting and its cache are picire's defaults.
"""

import json
import sys
import time

import picire


class Spent(picire.ReductionStopped):
    pass


def say(message):
    print(json.dumps(message), flush=True)


def reduce(ids, star):
    waiting = asked = 0
    left = None

    def test(config, content, config_id):
        nonlocal waiting, asked
        start = time.perf_counter()
        say({"test": config})
        answer = json.loads(sys.stdin.readline())
        waiting += time.perf_counter() - start
        asked += 1
        if answer["spent"]:
            raise Spent()
        return picire.Outcome.FAIL if answer["interesting"] else picire.Outcome.PASS

    start = time.perf_counter()
    stopped = False
    try:
        left = picire.DD(test, dd_star=star)(ids)
        # picire stops at one item and never offers the empty list. Here "none of
        # them" is a fair question, so it is asked once.
        if len(left) == 1 and test([], None, None) is picire.Outcome.FAIL:
            left = []
    except Spent:
        left, stopped = left or ids, True
    except picire.ReductionException as e:
        if not isinstance(e.__cause__, Spent):  # only a used-up limit may end a search early
            raise
        left, stopped = e.result, True
    total = time.perf_counter() - start
    return {"done": left, "stopped": stopped, "asked": asked, "own_micros": round((total - waiting) * 1e6)}


say({"picire": picire.__version__, "python": sys.version.split()[0]})
for line in sys.stdin:
    case = json.loads(line)
    say(reduce(case["ids"], case["star"]))
