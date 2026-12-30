"""The booking service after the fix: the write itself checks that the seat is free."""

import uuid


def create(db, seat):
    db.execute("CREATE TABLE IF NOT EXISTS seat (id TEXT PRIMARY KEY, owner TEXT, receipt TEXT)")
    db.execute("INSERT INTO seat VALUES (?, NULL, NULL)", (seat,))


def reserve(db, seat, buyer):
    receipt = uuid.uuid4().hex
    taken = db.execute(
        "UPDATE seat SET owner = ?, receipt = ? WHERE id = ? AND owner IS NULL", (buyer, receipt, seat)
    ).rowcount
    if taken:
        return "confirmed", buyer, receipt
    owner, receipt = db.execute("SELECT owner, receipt FROM seat WHERE id = ?", (seat,)).fetchone()
    return ("confirmed", owner, receipt) if owner == buyer else ("occupied", owner, "")


def read(db, seat):
    (owner,) = db.execute("SELECT owner FROM seat WHERE id = ?", (seat,)).fetchone()
    return ("owned", owner) if owner else ("free", "")
