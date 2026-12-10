#!/bin/bash
# Removes every copy of Sublime Text: /Applications, user home folders, and anywhere Spotlight finds it.
# User settings in ~/Library/Application Support/Sublime Text are left in place.

is_sublime_text() {
    local id
    id=$(/usr/bin/defaults read "$1/Contents/Info" CFBundleIdentifier 2>/dev/null)
    [[ "$id" == com.sublimetext.* ]]
}

list_copies() {
    {
        echo "/Applications/Sublime Text.app"
        for home in /Users/*; do
            for dir in Applications Downloads Desktop Documents; do
                echo "$home/$dir/Sublime Text.app"
            done
        done
        /usr/bin/mdfind "kMDItemCFBundleIdentifier == 'com.sublimetext.*'" 2>/dev/null
    } | /usr/bin/sort -u | while IFS= read -r app; do
        [[ "$app" == *.app && -d "$app" ]] || continue
        if is_sublime_text "$app"; then
            echo "$app"
        fi
    done
}

/usr/bin/pkill -f "Sublime Text.app/Contents/MacOS" 2>/dev/null

list_copies | while IFS= read -r app; do
    echo "Removing $app"
    /bin/rm -rf "$app"
done

for link in /usr/local/bin/subl /opt/homebrew/bin/subl; do
    if [[ -L "$link" && "$(/usr/bin/readlink "$link")" == *"Sublime Text.app"* ]]; then
        /bin/rm -f "$link"
    fi
done

remaining=$(list_copies)
if [[ -n "$remaining" ]]; then
    echo "Sublime Text is still present:"
    echo "$remaining"
    exit 1
fi
echo "Sublime Text removed."
