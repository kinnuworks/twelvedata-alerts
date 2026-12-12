# Design check: after
URL: http://localhost:8091/?user=demo-desk

- pass: contrast (axe): 0 issues at 1440, 0 at 375
- pass: no sideways scroll at 375 (page is 375px wide)
- pass: no text under 13px (0 found at 1440 or 1080p)
- pass: no text under 13px on the phone (0 found)
- FAIL: first screen uses at most three text sizes (found 4: 13px, 16px, 32px, 62px)
- pass: no placeholder or invented-looking text
- pass: no broken images
- pass: no script errors
- pass: reduced motion flag set (data-motion=reduce); look at after-reduced-motion.png
- pass: no-WebGL fallback (data-webgl=null); look at after-no-webgl.png
    runtime.js is not loaded, so no flags are set
- pass: first screen in about 2 s: FCP 448 ms, LCP 448 ms, load 863 ms (cold cache, 2x CPU, 20 Mbps)
- pass: every state passes text size, phone width and contrast at 1440 and 375 (empty, loading, error, result)

## Default AI look (anything the base reference does itself is allowed)
- pass: fonts loaded (manrope, geist, jetbrains mono)
- pass: white page, not cream or beige, unless the reference is (page #181818)
- pass: no purple or blue-violet gradient wash
- pass: no gradient text (0)
- pass: no glass blur everywhere (0 blurred surfaces)
- pass: no tracked all-caps labels everywhere (35, reference has 4)
- pass: no small mono labels outside code (179, reference has 4)
- pass: no "A · B · C" meta strings (1)
- pass: no 01 / 02 / 03 markers (0)
- pass: no arrow on every link or button (0)
- pass: no emoji in headings, buttons or nav (0)
- pass: no single accented word in the headline
- pass: not a centred hero over three cards
- pass: at most two families plus a mono (Manrope, JetBrains Mono, Geist)

## First screen, slot for slot against the reference (https://www.codex.io/)
Every FAIL line here gets fixed. Only the words, data and product inside each slot are ours.
- pass: page colour (ours #181818, reference #181818)
- pass: header: logo, 4 links and a "G E T S T A R T E D G E T S T " button (#e5ff5d) (ours: 3 links, "Trader demo-desk ▾" button)
- pass: no pill above the headline (ours: none)
- pass: headline: 2 lines, 6 words (ours 1 lines, 6 words)
- FAIL: text under the headline: 1 lines, about 9 words (ours: 13 lines, 37 words)
- pass: buttons under the headline: 0 (ours 0)
- pass: no small print between the text and the visual (ours: 0 lines)
- pass: main visual on the first screen: <canvas> 1278×738 at y=64 (ours: <main> 1280×2480 at y=417)
- FAIL: main visual starts at about the same height (ours y=417, reference y=64)
- pass: backdrop behind the headline: gradient (ours: gradient); draw our own in the same style
- FAIL: accent colours come from the reference (#e5ff5d); ours adds #00e599, #ffcb6b, #ff6b8a

## Fidelity to the base reference (https://www.codex.io/)
Each DIFFERS line is either fixed or explained in STATE.md.
- match: same light or dark page (ours #181818, reference #181818)
- match: display-to-body size ratio (ours 62/13px, reference 62/14px)
- match: display weight (ours 500, reference 500)
- match: display tracking (ours -0.04em, reference -0.04em)
- match: display case and style (ours none/normal, reference none/normal)
- match: body size (ours 13px, reference 14px)
- match: display face is not a generic fallback (ours Geist, reference Geist)
- match: body face is not a generic fallback (ours JetBrains Mono, reference Manrope)
- match: primary button corners (ours 4, reference 4)
- match: primary button height (ours 40px, reference 48px)
- match: primary button case (ours uppercase, reference uppercase)
- match: primary button colour logic (ours #e5ff5d, reference #e5ff5d: coloured accent)
- DIFFERS: card corners (ours 7px, reference 15px)
- DIFFERS: card edge: border 1px #ffffff/none, shadow none/none (ours/reference)
- match: container width (ours 1280px, reference 1280px)
- DIFFERS: section spacing (ours 56px, reference 192px)
- match: hero layout (ours centred, product below, reference centred, media behind)
- match: depth style: shadows used (reference used)

Screenshots:
- design/shots/after-1440.png
- design/shots/after-375.png
- design/shots/after-1080p.png
- design/shots/after-1440-320w.png
- design/shots/after-reduced-motion.png
- design/shots/after-no-webgl.png
- design/shots/after-state-empty.png
- design/shots/after-state-empty-375.png
- design/shots/after-state-loading.png
- design/shots/after-state-loading-375.png
- design/shots/after-state-error.png
- design/shots/after-state-error-375.png
- design/shots/after-state-result.png
- design/shots/after-state-result-375.png

Still to judge by eye (checklist.md): every state designed, nothing invented, 1080p text readable, thumbnail test, reference test, stranger test.
