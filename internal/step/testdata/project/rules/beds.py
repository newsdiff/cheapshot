"""What the rules of more than one workflow could use."""


def of_bed(bed, items):
    return [item for item in items if item["bed"] == bed["id"]]
