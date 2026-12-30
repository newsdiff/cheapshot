from beds import of_bed


def drop_lost_beds(beds, logs):
    """A log leaves with its bed."""
    held = [bed["id"] for bed in beds]
    return {"logs": [log for log in logs if log["bed"] in held]}


def read_bed_input(item, notes, logs):
    """A bed is read when it has an unread note, and told what it held before."""
    unread = [note["text"] for note in of_bed(item, notes) if note["unread"]]
    if not unread:
        return {}
    given = {"bed": item, "note": " ".join(unread)}
    kept = of_bed(item, logs)
    if not kept:
        return {"form": "new", "input": given}
    return {"form": "update", "input": {**given, "kept": [plant["plant"] for plant in kept[0]["plants"]]}}


def enter_readings(logs, readings):
    """A new reading of a plant takes the place of the old one."""
    by_bed = {log["bed"]: {plant["plant"]: plant for plant in log["plants"]} for log in logs}
    for reading in readings:
        plants = by_bed.setdefault(reading["item"]["id"], {})
        for plant in reading["answer"]["plants"]:
            plants[plant["plant"]] = {key: plant[key] for key in ("plant", "state", "quote")}
    return {"logs": [{"bed": bed, "plants": list(plants.values())} for bed, plants in by_bed.items()]}


def sheet_input(beds, logs, last_sheet):
    """Every plant is a line of its bed."""
    plants = [{"bed": log["bed"], **plant} for log in logs for plant in log["plants"]]
    return {"now": {"beds": beds, "plants": plants}, "before": last_sheet}


def keep_sheet(sheet):
    """The next walk is compared with this sheet."""
    return {"last_sheet": sheet["statements"]}
