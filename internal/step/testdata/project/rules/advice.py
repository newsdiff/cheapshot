def advise_input(sheet):
    """Advice is asked for when a line is new, changed or gone."""
    if not sheet["new"] + sheet["changed"] + sheet["gone"]:
        return {}
    return {"form": "only", "input": {"sheet": sheet["update_texts"]["sheet"], "gone": sheet["gone"]}}


def tidy_advice(answer):
    """No advice is a rule of the garden too."""
    if not answer["advice"]:
        raise ValueError(f"no {'advice'!r}")
    return {"advice": answer["advice"].strip()}


def advice_is_short(input, answer):
    """The advice is one sentence."""
    return {"faults": ["the advice is longer than one sentence"] if answer["advice"].count(".") > 1 else []}
