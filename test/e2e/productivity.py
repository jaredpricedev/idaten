"""Practice-team regression checks. Run like practice.py with a dev or preview URL."""
import os
import re

from playwright.sync_api import expect, sync_playwright

from practice import practice


def command(page, value):
    page.keyboard.press("Control+k")
    box = page.locator(".sh-switcher [role=combobox]")
    box.fill(">" + value)
    box.press("Enter")
    expect(box).to_have_count(0)


def desktop(browser):
    page = practice(browser)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))
    html = page.locator("html")
    expect(html).to_have_attribute("data-ultra", "off")
    first = page.locator(".cu-main").first
    first.focus()
    expect(page.locator(".ctx")).to_contain_text("patch dev first")
    for label in ("Show thread", "Show channel context"):
        page.keyboard.down("Space")
        expect(page.get_by_role("button", name=label, exact=True)).to_be_visible()
        page.keyboard.up("Space")
        expect(page.get_by_role("button", name=label, exact=True)).to_have_count(0)
        page.locator(".cu-right .view-head").get_by_role("button", name=re.compile("^Show (channel context|thread)$")).click()
        first.focus()
    save = page.locator(".cu-tools [aria-pressed]")
    page.keyboard.press("s")
    expect(save).to_have_attribute("aria-pressed", "true")
    page.keyboard.press("s")
    expect(save).to_have_attribute("aria-pressed", "false")

    page.locator(".side-row", has_text="platform-help").click()
    msg = page.locator("article.msg").first
    msg.hover()
    msg.get_by_role("button", name="Reply in thread").click()
    thread = page.locator(".thread [data-mid]:has(article.msg)").first
    expect(thread).to_be_visible()
    root = thread.get_attribute("data-mid")
    def position():
        return page.locator(".chat .tl-box").evaluate("""box => {
            const top = box.getBoundingClientRect().top
            const row = [...box.querySelectorAll('[data-mid]')].find(r => r.getBoundingClientRect().bottom > top)
            return [row.dataset.mid, Math.round(row.getBoundingClientRect().top - top)]
        }""")

    anchor, offset = position()
    command(page, "park conversation")
    expect(page).to_have_url(re.compile("/catch-up$"))
    expect(page.locator(".side-row", has_text="platform-help")).to_have_count(0)
    page.locator(".side-parked").click()
    page.locator(".dialog .sh-pick", has_text="platform-help").click()
    expect(thread).to_have_attribute("data-mid", root)
    expect(page.locator(f'.chat [data-mid="{anchor}"][data-lit]')).to_be_visible()
    message, current = position()
    assert message == anchor and abs(current - offset) <= 1, (message, current, anchor, offset)
    expect(page.locator(".side-parked")).to_have_count(0)

    command(page, "search messages")
    search = page.locator(".find-box input")
    search.fill("patch")
    search.press("Enter")
    page.get_by_role("button", name="Pin search", exact=True).click()
    expect(page.get_by_text("Updates while open")).to_be_visible()
    page.get_by_role("button", name="Clear search").click()
    expect(page.get_by_role("heading", name="Pinned searches")).to_be_visible()
    command(page, "search for patch")
    expect(search).to_have_value("patch")
    page.get_by_role("button", name="Unpin search", exact=True).click()
    expect(page.get_by_role("button", name="Pin search", exact=True)).to_be_visible()

    command(page, "ultra")
    expect(html).to_have_attribute("data-motion", "ultra")
    command(page, "pause animations")
    expect(html).to_have_attribute("data-motion", "standard")
    command(page, "resume animations")
    expect(html).to_have_attribute("data-motion", "ultra")
    command(page, "macros")
    page.get_by_label("Macro name").fill("Take watch")
    page.get_by_role("button", name="Save macro").click()
    expect(page.get_by_label("Edit Take watch")).to_be_visible()
    command(page, "take watch")
    expect(page.locator(".incident-strip")).to_be_visible()
    expect(page).to_have_url(re.compile("/work/replay"))
    expect(html).to_have_attribute("data-motion", "standard")
    expect(page.locator(".side-me")).to_contain_text("On Call")
    timeline = page.get_by_role("slider", name="Replay timeline")
    expect(timeline).to_have_value("0")
    timeline.press("ArrowRight")
    expect(timeline).to_have_value("1")
    expect(page.locator(".shift-player")).to_contain_text("took ownership")
    page.get_by_role("button", name="Play events").click()
    page.get_by_role("button", name="Pause replay").click()
    page.locator(".incident-strip").get_by_text("Handover").click()
    expect(page).to_have_url(re.compile("/work/handover"))
    page.locator(".shift-section label", has_text="Open a bridge").click()
    page.get_by_role("button", name="Review handover").click()
    draft = page.get_by_label("Review and edit")
    expect(draft).to_have_value(re.compile("Write down what happened"))
    expect(draft).not_to_have_value(re.compile("Open a bridge"))
    draft.fill("Hand off to Ines")
    expect(draft).to_have_value("Hand off to Ines")
    page.get_by_role("button", name="Discard draft").click()
    page.locator(".side-row", has_text="alerts").click()
    page.locator(".incident-alerts", has_text="1 unclaimed").click()
    expect(page.locator(".panel")).to_contain_text("KubePodCrashLooping")
    page.get_by_label("End Incident mode").click()
    expect(html).to_have_attribute("data-motion", "ultra")
    command(page, "deep work")
    expect(page.locator(".side-me")).to_contain_text("Deep Work")
    command(page, "ultra")
    expect(html).to_have_attribute("data-ultra", "off")
    assert not errors, errors
    page.close()


def phone(browser):
    page = practice(browser, phone=True)
    page.set_viewport_size({"width": 320, "height": 760})
    command(page, "ultra")
    expect(page.locator("html")).to_have_attribute("data-ultra", "on")
    expect(page.locator("html")).to_have_attribute("data-motion", "standard")
    command(page, "macros")
    add = page.get_by_role("button", name="Add action")
    for _ in range(4):
        add.click()
    expect(add).to_be_disabled()
    page.get_by_label("Macro name").fill("A" * 48)
    page.get_by_role("button", name="Save macro").click()
    page.get_by_label("Run " + "A" * 48).click()
    expect(page.locator(".incident-strip")).to_be_visible()
    for section in [".incident-strip", "body"]:
        assert page.locator(section).evaluate("e => e.scrollWidth <= e.clientWidth")
    page.get_by_label("End Incident mode").click()
    expect(page.locator(".incident-strip")).to_have_count(0)
    page.close()


if __name__ == "__main__":
    with sync_playwright() as pw:
        chromium = pw.chromium.launch(executable_path=os.getenv("CHROMIUM"))
        desktop(chromium)
        phone(chromium)
        chromium.close()
    print("Productivity checks passed")
