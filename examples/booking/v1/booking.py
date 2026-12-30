"""The booking service as it was first written: look, then write."""

import uuid


def create(db, seat):
    db.execute("CREATE TABLE IF NOT EXISTS seat (id TEXT PRIMARY KEY, owner TEXT, receipt TEXT)")
    db.execute("INSERT INTO seat VALUES (?, NULL, NULL)", (seat,))


def reserve(db, seat, buyer):
    owner, receipt = db.execute("SELECT owner, receipt FROM seat WHERE id = ?", (seat,)).fetchone()
    if owner == buyer:
        return "confirmed", owner, receipt
    if owner:
        return "occupied", owner, ""
    receipt = uuid.uuid4().hex
    db.execute("UPDATE seat SET owner = ?, receipt = ? WHERE id = ?", (buyer, receipt, seat))
    return "confirmed", buyer, receipt


def read(db, seat):
    (owner,) = db.execute("SELECT owner FROM seat WHERE id = ?", (seat,)).fetchone()
    return ("owned", owner) if owner else ("free", "")
