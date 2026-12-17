-- Tab moves playback to the next monitor, wrapping after the last.
--
-- mpv has no property for how many screens there are, so the app passes the
-- count in (goplexcli-screens) along with the screen playback opened on
-- (goplexcli-screen). goplexcli-screen-known says whether mpv was pinned to that
-- screen; when it was not, the start is only the app's best guess, so after
-- each move the script checks the window really changed monitors and moves on
-- once more if it did not.
--
-- A fullscreen window does not follow a change of fs-screen by itself: the
-- move is leave fullscreen, then re-enter on the target. On macOS the
-- re-entry must not use native fullscreen (its own Space): mpv reports
-- fullscreen=yes but leaves a small window behind on the new monitor. So a
-- move switches to mpv's borderless fullscreen, which also has no slide
-- animation to wait out. After each move the window's size is checked
-- against the monitor's and fullscreen is toggled once more if it fell short.
-- Bound with add_key_binding, so a TAB line in the user's input.conf wins.
local count = tonumber(mp.get_opt("goplexcli-screens")) or 0
if count < 2 then return end

local current = tonumber(mp.get_opt("goplexcli-screen")) or 0
local known = mp.get_opt("goplexcli-screen-known") == "yes"
local SETTLE = 0.4   -- seconds for the window to leave fullscreen
local VERIFY = 1.2   -- seconds for it to land, full size, on the new monitor
local busy = false

-- Whether the window covers its monitor. Height has slack: native
-- fullscreen on a notched MacBook display stops below the notch.
local function fills()
    local ow = mp.get_property_number("osd-width", 0)
    local oh = mp.get_property_number("osd-height", 0)
    local dw = mp.get_property_number("display-width", 0)
    local dh = mp.get_property_number("display-height", 0)
    return dw > 0 and dh > 0 and ow >= dw * 0.95 and oh >= dh * 0.9
end

-- Leave fullscreen and come back, then call done.
local function refullscreen(done)
    mp.set_property_bool("fullscreen", false)
    mp.add_timeout(SETTLE, function()
        mp.set_property_bool("native-fs", false)  -- macOS only; an error elsewhere
        mp.set_property_bool("fullscreen", true)
        mp.add_timeout(VERIFY, done)
    end)
end

local function move(target, tries)
    local before = mp.get_property("display-names", "")
    mp.set_property_number("screen", target)
    mp.set_property_number("fs-screen", target)
    current = target
    mp.osd_message(string.format("Screen %d of %d", target + 1, count))
    local windowed = mp.get_property("platform") == "darwin"
        and not mp.get_property_bool("fullscreen")
    local function landed()
        if not known and tries < count - 1
            and mp.get_property("display-names", "") == before then
            -- The guess was wrong and this was the screen we were on.
            move((target + 1) % count, tries + 1)
            return
        end
        known = true
        if windowed or fills() then
            busy = false
        else
            refullscreen(function() busy = false end)
        end
    end
    if windowed then
        -- On macOS changing screen alone only affects the next window.
        -- Recreate the video output on the target without entering fullscreen
        -- (which would hide the Dock), preserving the configured driver list.
        local vo = mp.get_property_native("vo")
        mp.set_property("vo", "null")
        mp.set_property_native("vo", vo)
        mp.add_timeout(VERIFY, landed)
    else
        refullscreen(landed)
    end
end

mp.add_key_binding("TAB", "goplexcli-next-screen", function()
    if busy then return end
    busy = true
    move((current + 1) % count, 0)
end)
