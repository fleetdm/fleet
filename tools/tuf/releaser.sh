#!/bin/bash

#
# For usage documentation, see the README.md.
#

set -e

clean_up () {
    local status=$?; set +e # Keep the release's status, and attempt every removal even if one fails.
    echo "Cleaning up directories..."

    # Make sure (best effort) to remove the keys after we are done.
    rm -rf "$KEYS_DIRECTORY"
    rm -rf "$ARTIFACTS_DOWNLOAD_DIRECTORY"
    rm -rf "$GO_TOOLS_DIRECTORY"
    exit $status
}

setup () {
    echo "Running setup..."

    GO_TOOLS_DIRECTORY=$(mktemp -d)
    ARTIFACTS_DOWNLOAD_DIRECTORY=$(mktemp -d)
    SCRIPT_DIR=$( cd -- "$( dirname -- "${BASH_SOURCE[0]}" )" &> /dev/null && pwd )
    REPOSITORY_DIRECTORY=$TUF_DIRECTORY/repository
    STAGED_DIRECTORY=$TUF_DIRECTORY/staged
    KEYS_DIRECTORY=$TUF_DIRECTORY/keys
    if [[ -z $GIT_REPOSITORY_DIRECTORY ]]; then
        GIT_REPOSITORY_DIRECTORY=$( realpath "$SCRIPT_DIR/../.." )
    fi

    mkdir -p "$REPOSITORY_DIRECTORY"
    mkdir -p "$STAGED_DIRECTORY"

    cp -r "$KEYS_SOURCE_DIRECTORY" "$KEYS_DIRECTORY"

    # GITHUB_TOKEN is only necessary when releasing to edge.
    if [[ -n $GITHUB_TOKEN_1PASSWORD_PATH ]]; then
        GITHUB_TOKEN=$(op read "op://$GITHUB_TOKEN_1PASSWORD_PATH")
    fi

    # We only need to be logged in to github when releasing to edge.
    if [[ $ACTION == "release-to-edge" ]]; then
        if ! gh auth status >/dev/null 2>&1; then
            prompt "You need to login to Github using the cli."
            gh auth login
            prompt "Github login was successful."
        fi
    fi

    #
    # Passphrases need to be exported for use by `fleetctl updates` commands.
    #

    if [[ $ACTION == "release-to-edge" ]] || [[ $ACTION == "promote-edge-to-stable" ]] || [[ $ACTION == "release-swiftDialog-to-stable" ]] || [[ $ACTION == "release-windows-sign-in-to-stable" ]]; then
        FLEET_TARGETS_PASSPHRASE=$(op read "op://$TARGETS_PASSPHRASE_1PASSWORD_PATH")
        export FLEET_TARGETS_PASSPHRASE
        FLEET_SNAPSHOT_PASSPHRASE=$(op read "op://$SNAPSHOT_PASSPHRASE_1PASSWORD_PATH")
        export FLEET_SNAPSHOT_PASSPHRASE
        FLEET_TIMESTAMP_PASSPHRASE=$(op read "op://$TIMESTAMP_PASSPHRASE_1PASSWORD_PATH")
        export FLEET_TIMESTAMP_PASSPHRASE
    elif [[ $ACTION == "update-timestamp" ]]; then
        FLEET_TIMESTAMP_PASSPHRASE=$(op read "op://$TIMESTAMP_PASSPHRASE_1PASSWORD_PATH")
        export FLEET_TIMESTAMP_PASSPHRASE
    fi

    go build -o "$GO_TOOLS_DIRECTORY/replace" "$SCRIPT_DIR/../../tools/tuf/replace"
    go build -o "$GO_TOOLS_DIRECTORY/download-artifacts" "$SCRIPT_DIR/../../tools/tuf/download-artifacts"
}

pull_from_staging () {
    echo "Pulling repository from updates-staging.fleetctl.com... (--dryrun first)"
    rclone sync --verbose --checksum r2://updates-staging "$REPOSITORY_DIRECTORY" --dry-run
    prompt "Check if the above --dry-run looks good (no output means nothing to update)."
    rclone sync --verbose --checksum r2://updates-staging "$REPOSITORY_DIRECTORY"
}

promote_component_edge_to_stable () {
    component_name=$1
    component_version=$2

    IFS='.' read -r -a version_parts <<< "$component_version"
    major=${version_parts[0]}
    minor=${version_parts[1]}

    pushd "$TUF_DIRECTORY"
    case $component_name in
        orbit)
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/orbit/macos/edge/orbit" --platform macos --name orbit --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/orbit/linux/edge/orbit" --platform linux --name orbit --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/orbit/linux-arm64/edge/orbit" --platform linux-arm64 --name orbit --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/orbit/windows/edge/orbit.exe" --platform windows --name orbit --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/orbit/windows-arm64/edge/orbit.exe" --platform windows-arm64 --name orbit --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            ;;
        desktop)
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/desktop/macos/edge/desktop.app.tar.gz" --platform macos --name desktop --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/desktop/linux/edge/desktop.tar.gz" --platform linux --name desktop --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/desktop/linux-arm64/edge/desktop.tar.gz" --platform linux-arm64 --name desktop --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/desktop/windows/edge/fleet-desktop.exe" --platform windows --name desktop --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/desktop/windows-arm64/edge/fleet-desktop.exe" --platform windows-arm64 --name desktop --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            ;;
        osqueryd)
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/osqueryd/macos-app/edge/osqueryd.app.tar.gz" --platform macos-app --name osqueryd --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/osqueryd/linux/edge/osqueryd" --platform linux --name osqueryd --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/osqueryd/linux-arm64/edge/osqueryd" --platform linux-arm64 --name osqueryd --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/osqueryd/windows/edge/osqueryd.exe" --platform windows --name osqueryd --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$REPOSITORY_DIRECTORY/targets/osqueryd/windows-arm64/edge/osqueryd.exe" --platform windows-arm64 --name osqueryd --version "$component_version" -t "$major.$minor" -t "$major" -t stable
            ;;
        *)
            echo "Unknown component $component_name"
            exit 1
            ;;
    esac
    popd
}

update_osquery_schema_and_flags () {
    version=$1

    GO_TOOLS_DIRECTORY=$(mktemp -d)
    SCRIPT_DIR=$( cd -- "$( dirname -- "${BASH_SOURCE[0]}" )" &> /dev/null && pwd )
    go build -o "$GO_TOOLS_DIRECTORY/replace" "$SCRIPT_DIR/../../tools/tuf/replace"

    pushd "$GIT_REPOSITORY_DIRECTORY"
    branch_name=update-osquery-schema-v$version
    git checkout -b "$branch_name"

    # 1. Update the version used to generate the osquery schema in Fleet.
    pushd website
    "$GO_TOOLS_DIRECTORY/replace" ./config/custom.js "versionOfOsquerySchemaToUseWhenGeneratingDocumentation: .+\n" "versionOfOsquerySchemaToUseWhenGeneratingDocumentation: '$version',\n"
    npm install
    ./node_modules/sails/bin/sails.js run generate-merged-schema
    popd
    git add ./website/config/custom.js
    git add ./schema/osquery_fleet_schema.json

    # 2. Update cli/flags.
    "$GO_TOOLS_DIRECTORY/replace" ./tools/osquery-agent-options/main.go "osqueryVersion = .+\n" "osqueryVersion = \"$version\"\n"
    pushd server/fleet/
    go generate
    popd
    git add ./tools/osquery-agent-options/main.go
    git add ./server/fleet/agent_options_generated.go

    # 3. Update osquery version used for dev/test.
    "$GO_TOOLS_DIRECTORY/replace" ./tools/tuf/test/create_repository.sh "OSQUERY_VERSION=.+\n" "OSQUERY_VERSION=$version\n"
    git add ./tools/tuf/test/create_repository.sh

    # 4. Check for manual changes.
    prompt "Make sure to check for OS-specific osquery flags in $version. If there are any make sure to 'git add' them. See ./tools/osquery-agent-options/README.md"

    # 5. Commit and PR.
    git commit -m "Update osquery schemas and flags to $version"
    git push origin "$branch_name"
    prompt "A PR will be created to update osquery schema and flags."
    gh pr create -f -B main -t "Update osquery schema and flags to $version"
    popd
}

promote_edge_to_stable () {
    cd "$REPOSITORY_DIRECTORY"
    if [[ $COMPONENT == "fleetd" ]]; then
        echo "Promoting fleetd from edge to stable..."
        promote_component_edge_to_stable orbit "$VERSION"
        promote_component_edge_to_stable desktop "$VERSION"
    elif [[ $COMPONENT == "osqueryd" ]]; then
        echo "Promoting osqueryd from edge to stable..."
        promote_component_edge_to_stable osqueryd "$VERSION"
    else
        echo "Unsupported component: $COMPONENT"
        exit 1
    fi
}

# Prints the commit a full ref (refs/tags/... or refs/heads/...) points to, used to pin downloads to that commit's build.
# Fails if the local ref doesn't match origin's, so that a stale checkout can't select a superseded build.
resolve_commit () {
    local ref=$1 local_sha remote_sha
    if ! local_sha=$(git -C "$GIT_REPOSITORY_DIRECTORY" rev-parse --verify --quiet "$ref"); then
        echo "$ref isn't in $GIT_REPOSITORY_DIRECTORY, run 'git fetch origin $ref:$ref' first." >&2
        return 1
    fi
    remote_sha=$(git -C "$GIT_REPOSITORY_DIRECTORY" ls-remote origin "$ref" | cut -f1)
    if [[ "$local_sha" != "$remote_sha" ]]; then
        echo "$ref is $local_sha in $GIT_REPOSITORY_DIRECTORY but '$remote_sha' in origin, they must match." >&2
        return 1
    fi
    git -C "$GIT_REPOSITORY_DIRECTORY" rev-parse --verify "$ref^{commit}"
}

release_fleetd_to_edge () {
    echo "Releasing fleetd to edge..."
    local commit
    ORBIT_TAG="orbit-v$VERSION"
    if [[ "$SKIP_PR_AND_TAG_PUSH" != "1" ]]; then
        prompt "A tag will be pushed to trigger a Github Action to build desktop and orbit."
        pushd "$GIT_REPOSITORY_DIRECTORY"
        git tag "$ORBIT_TAG"
        git push origin "$ORBIT_TAG"
        popd
    fi
    commit=$(resolve_commit "refs/tags/$ORBIT_TAG")
    DESKTOP_ARTIFACT_DOWNLOAD_DIRECTORY="$ARTIFACTS_DOWNLOAD_DIRECTORY/desktop"
    mkdir -p "$DESKTOP_ARTIFACT_DOWNLOAD_DIRECTORY"
    "$GO_TOOLS_DIRECTORY/download-artifacts" desktop \
        --git-tag "$ORBIT_TAG" \
        --git-commit "$commit" \
        --output-directory "$DESKTOP_ARTIFACT_DOWNLOAD_DIRECTORY" \
        --github-username "$GITHUB_USERNAME" --github-api-token "$GITHUB_TOKEN" \
        --retry
    ORBIT_ARTIFACT_DOWNLOAD_DIRECTORY="$ARTIFACTS_DOWNLOAD_DIRECTORY/orbit"
    mkdir -p "$ORBIT_ARTIFACT_DOWNLOAD_DIRECTORY"
    "$GO_TOOLS_DIRECTORY/download-artifacts" orbit \
        --git-tag "$ORBIT_TAG" \
        --git-commit "$commit" \
        --output-directory "$ORBIT_ARTIFACT_DOWNLOAD_DIRECTORY" \
        --github-username "$GITHUB_USERNAME" --github-api-token "$GITHUB_TOKEN" \
        --retry
    pushd "$TUF_DIRECTORY"
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$ORBIT_ARTIFACT_DOWNLOAD_DIRECTORY/macos/orbit" --platform macos --name orbit --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$ORBIT_ARTIFACT_DOWNLOAD_DIRECTORY/linux/orbit" --platform linux --name orbit --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$ORBIT_ARTIFACT_DOWNLOAD_DIRECTORY/linux-arm64/orbit" --platform linux-arm64 --name orbit --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$ORBIT_ARTIFACT_DOWNLOAD_DIRECTORY/windows/orbit.exe" --platform windows --name orbit --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$ORBIT_ARTIFACT_DOWNLOAD_DIRECTORY/windows-arm64/orbit.exe" --platform windows-arm64 --name orbit --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$DESKTOP_ARTIFACT_DOWNLOAD_DIRECTORY/macos/desktop.app.tar.gz" --platform macos --name desktop --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$DESKTOP_ARTIFACT_DOWNLOAD_DIRECTORY/linux/desktop.tar.gz" --platform linux --name desktop --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$DESKTOP_ARTIFACT_DOWNLOAD_DIRECTORY/linux-arm64/desktop.tar.gz" --platform linux-arm64 --name desktop --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$DESKTOP_ARTIFACT_DOWNLOAD_DIRECTORY/windows/fleet-desktop.exe" --platform windows --name desktop --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$DESKTOP_ARTIFACT_DOWNLOAD_DIRECTORY/windows-arm64/fleet-desktop.exe" --platform windows-arm64 --name desktop --version "$VERSION" -t edge
    popd
}

create_fleetd_release_pr () {
    echo "Creating a PR against main for fleetd release changelog..."
    BRANCH_NAME=release-fleetd-v$VERSION
    pushd "$GIT_REPOSITORY_DIRECTORY"
    # Create a branch to make the changelog update on.
    git checkout -b "${BRANCH_NAME}-changelog"
    make changelog-orbit version="$VERSION"
    ORBIT_CHANGELOG=orbit/CHANGELOG.md
    git add "$ORBIT_CHANGELOG"
    git commit -m "Release fleetd $VERSION"
    # Checkout the main branch.
    git checkout main
    # Create a new branch to cherry pick the changelog commit to.
    git checkout -b "$BRANCH_NAME"
    # Cherry pick the changelog commit to the new branch.
    git cherry-pick "${BRANCH_NAME}-changelog"
    # Create a new PR with the changelog.
    gh pr create -f -B main -t "Update changelog for fleetd $VERSION release"
    # Delete the changelog branch.
    git branch -D "${BRANCH_NAME}-changelog"
    popd
}

release_osqueryd_to_edge () {
    echo "Releasing osqueryd to edge..."
    local commit
    BRANCH_NAME=release-osqueryd-v$VERSION
    if [[ "$SKIP_PR_AND_TAG_PUSH" != "1" ]]; then
        prompt "A branch and PR for bumping the osquery version will be created."
        pushd "$GIT_REPOSITORY_DIRECTORY"
        git checkout -b "$BRANCH_NAME"
        # Update the version used to build osqueryd targets.
        "$GO_TOOLS_DIRECTORY/replace" .github/workflows/generate-osqueryd-targets.yml "OSQUERY_VERSION: .+\n" "OSQUERY_VERSION: $VERSION\n"
        # Update the version used to test fleetd changes.
        "$GO_TOOLS_DIRECTORY/replace" .github/workflows/fleet-and-orbit.yml "OSQUERY_VERSION: .+\n" "OSQUERY_VERSION: $VERSION\n"
        git add .github/workflows/generate-osqueryd-targets.yml .github/workflows/fleet-and-orbit.yml
        git commit -m "Bump osqueryd version to $VERSION"
        git push origin "$BRANCH_NAME"
        prompt "A PR will be created to trigger a Github Action to build osqueryd."
        gh pr create -f -B main -t "Release osqueryd $VERSION"
        popd
    fi
    commit=$(resolve_commit "refs/heads/$BRANCH_NAME")
    OSQUERYD_ARTIFACT_DOWNLOAD_DIRECTORY="$ARTIFACTS_DOWNLOAD_DIRECTORY/osqueryd"
    mkdir -p "$OSQUERYD_ARTIFACT_DOWNLOAD_DIRECTORY"
    "$GO_TOOLS_DIRECTORY/download-artifacts" osqueryd \
        --git-branch "$BRANCH_NAME" \
        --git-commit "$commit" \
        --output-directory "$OSQUERYD_ARTIFACT_DOWNLOAD_DIRECTORY" \
        --github-username "$GITHUB_USERNAME" \
        --github-api-token "$GITHUB_TOKEN" \
        --retry
    pushd "$TUF_DIRECTORY"
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$OSQUERYD_ARTIFACT_DOWNLOAD_DIRECTORY/macos/osqueryd.app.tar.gz" --platform macos-app --name osqueryd --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$OSQUERYD_ARTIFACT_DOWNLOAD_DIRECTORY/linux/osqueryd" --platform linux --name osqueryd --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$OSQUERYD_ARTIFACT_DOWNLOAD_DIRECTORY/linux-arm64/osqueryd" --platform linux-arm64 --name osqueryd --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$OSQUERYD_ARTIFACT_DOWNLOAD_DIRECTORY/windows/osqueryd.exe" --platform windows --name osqueryd --version "$VERSION" -t edge
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$OSQUERYD_ARTIFACT_DOWNLOAD_DIRECTORY/windows-arm64/osqueryd.exe" --platform windows-arm64 --name osqueryd --version "$VERSION" -t edge
    popd
}

release_to_edge () {
    if [[ $COMPONENT == "fleetd" ]]; then
        release_fleetd_to_edge
    elif [[ $COMPONENT == "osqueryd" ]]; then
        release_osqueryd_to_edge
    else
        echo "Unsupported component: $COMPONENT"
        exit 1
    fi
}

update_timestamp () {
    pushd "$TUF_DIRECTORY"
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates timestamp
    popd
}

push_to_staging () {
    echo "Running --dryrun push of repository to updates-staging.fleetdm.com..."
    rclone sync --verbose --checksum "$REPOSITORY_DIRECTORY" r2://updates-staging --dry-run
    echo "INFO: This step will push the release to updates-staging.fleetdm.com (staging)..."
    prompt "Check if the above --dry-run looks good."
    # First push the targets/ to avoid sha256 errors on clients.
    rclone sync --verbose --checksum "$REPOSITORY_DIRECTORY/targets/" r2://updates-staging/targets/
    # Then push the rest (json metadata files).
    rclone sync --verbose --checksum "$REPOSITORY_DIRECTORY" r2://updates-staging
    echo "Release has been pushed to staging!"
    echo "NOTE: You might see some clients failing to upgrade due to some sha256 mismatches."
    echo "These temporary failures are expected because it takes some time for caches to be invalidated (these errors should go away after a few minutes minutes)."
}

release_to_production () {
    echo "Running --dryrun server side copy from updates-staging.fleetdm.com to updates.fleetdm.com..."
    rclone sync --verbose --checksum r2://updates-staging r2://updates --dry-run

    echo "WARNING: This step will release to updates.fleetdm.com (production) doing a server copy from updates-staging.fleetdm.com..."
    prompt "Check if the above --dry-run looks good."
    # First push the targets/ to avoid sha256 errors on clients.
    rclone sync --verbose --checksum r2://updates-staging/targets/ r2://updates/targets/
    # Then push the rest (json metadata files).
    rclone sync --verbose --checksum r2://updates-staging r2://updates

    echo "Release has been pushed to production!"
    echo "NOTE: You might see some clients failing to upgrade due to some sha256 mismatches."
    echo "These temporary failures are expected because it takes some time for caches to be invalidated (these errors should go away after a few minutes minutes)."

    if [[ $COMPONENT == "fleetd" ]]; then
        # Match the version as a whole token so e.g. 1.2.3 doesn't match a 1.2.30 milestone.
        milestones=$(curl -s 'https://api.github.com/repos/fleetdm/fleet/milestones?per_page=100' | jq -c --arg v "$VERSION" '[.[]|select(.title | test("(^|[^0-9.])" + ($v | gsub("\\."; "\\.")) + "($|[^0-9.])"))]')
        milestone_count=$(jq 'length' <<< "$milestones")
        milestone_title=""
        milestone_url=""
        if [[ $milestone_count == "1" ]]; then
            milestone_title=$(jq -r '.[0].title' <<< "$milestones")
            milestone_url=$(jq -r '.[0].html_url' <<< "$milestones")
        fi
        prompt "Sleep 5 minutes and trigger workflow to update orbit/TUF.md"
        # Sleeping 5 minutes to allow for Cloudflare caches to clear.
        sleep 300
        gh workflow run "Update documentation of current versions of TUF fleetd components"
        conclude_fleetd_milestone
    fi
}

# Stories must go through confirm and celebrate instead of being closed with the rest of the milestone.
conclude_fleetd_milestone () {
    if [[ -z $milestone_title ]]; then
        if [[ $milestone_count -gt 1 ]]; then
            echo "Multiple milestones match fleetd $VERSION:"
            jq -r '.[] | "  \(.title) \(.html_url)"' <<< "$milestones"
        else
            echo "No milestone found for fleetd $VERSION."
        fi
        prompt "When releasing to stable, conclude the milestone manually following https://fleetdm.com/handbook/engineering#conclude-current-milestone."
        return
    fi
    printf "Is this a stable release? If so, this script will attempt to move %s stories to 'Confirm and celebrate' and close its bugs and sub-tasks now. [yes/no] " "$milestone_title"
    confirmed=false
    while read -r word; do
        if [[ "$word" == "yes" ]]; then
            confirmed=true
            printf "\n"
            break
        elif [[ "$word" == "no" ]]; then
            printf "\n"
            return
        fi
    done
    if [[ $confirmed != true ]]; then
        return
    fi
    echo "Running 'gm milestone view $milestone_title --all-issues --workflow milestone-close' (press q to exit when it finishes)..."
    (cd "$GIT_REPOSITORY_DIRECTORY/tools/github-manage" && go run ./cmd/gm milestone view "$milestone_title" --all-issues --workflow milestone-close)
    prompt "Confirm all $milestone_title stories are in 'Confirm and celebrate' on https://github.com/orgs/fleetdm/projects/67, then close the $milestone_url milestone following https://fleetdm.com/handbook/engineering#conclude-current-milestone."
}

prompt () {
    printf "%s\n" "$1"
    printf "Type 'yes' to continue... "
    while read -r word;
    do
        if [[ "$word" == "yes" ]]; then
            printf "\n"
            return
        fi
    done
}

print_reminder () {
    if [[ $ACTION == "release-to-edge" ]]; then
        if [[ $COMPONENT == "fleetd" ]]; then
            prompt "To smoke test the release make sure to generate and install fleetd with 'fleetctl package [...] --update-url=https://updates-staging.fleetdm.com --update-interval=1m --orbit-channel=edge --desktop-channel=edge' on Linux amd64, Linux arm64, Windows, and macOS."
            milestone_url=$(curl -s 'https://api.github.com/repos/fleetdm/fleet/milestones?per_page=100' | jq -r ".[]|select(.title | contains(\"$VERSION\")).html_url")
            echo "Milestone checks:"
            if [[ -n $milestone_url ]]; then
                prompt "1. It seems fleetd version $VERSION milestone is: $milestone_url"
            else
                prompt "1. fleetd $VERSION has a milestone in https://github.com/fleetdm/fleet/milestones"
            fi
            echo "Orbit changes:"
            cat orbit/changes/*
            echo 
            prompt "2. All items above under orbit/changes/ correspond to a Github issue"
            prompt "3. All items in the $VERSION milestone are in 'Ready for release'"
        elif [[ $COMPONENT == "osqueryd" ]]; then
            prompt "To smoke test the release make sure to generate and install fleetd with 'fleetctl package [...] --update-url=https://updates-staging.fleetdm.com --osqueryd-channel=edge --update-interval=1m' on Linux amd64, Linux arm64, Windows, and macOS."
        fi
    elif [[ $ACTION == "promote-edge-to-stable" ]]; then
        prompt "To smoke test the release make sure to generate and install fleetd with 'fleetctl package [...] --update-url=https://updates-staging.fleetdm.com --update-interval=1m' on Linux amd64, Linux arm64, Windows, and macOS."
    elif [[ $ACTION == "update-timestamp" ]]; then
        :
    elif [[ $ACTION == "release-to-production" ]]; then
        prompt "To smoke test the release make sure to generate and install fleetd with on Linux amd64, Linux arm64, Windows, and macOS. Use 'fleetctl package [...] --update-interval=1m --orbit-channel=edge --desktop-channel=edge' if you are releasing fleetd to 'edge' or 'fleetctl package [...] --update-interval=1m --osqueryd-channel=edge' if you are releasing osquery to 'edge'."
    elif [[ $ACTION == "create-fleetd-release-pr" ]]; then
        :
    elif [[ $ACTION == "update-osquery-schema" ]]; then
        :
    elif [[ $ACTION == "release-swiftDialog-to-stable" ]]; then
        prompt "We don't have/use edge channel for swiftDialog, so (currently) we can only release to stable."
    elif [[ $ACTION == "release-windows-sign-in-to-stable" ]]; then
        prompt "We don't have/use edge channel for windows-sign-in, so (currently) we can only release to stable."
    else
        echo "Unsupported action: $ACTION"
        exit 1
    fi
}

fleetctl_version_check () {
    echo "Using '$GIT_REPOSITORY_DIRECTORY/build/fleetctl'"
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" --version
    prompt "Make sure the fleetctl executable and version are correct."
}

release_swiftDialog_to_stable () {
    pushd "$TUF_DIRECTORY"
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$SWIFT_DIALOG_PATH" --platform macos --name swiftDialog --version "$VERSION" -t stable
    popd
}

release_windows_sign_in_to_stable () {
    echo "Releasing windows-sign-in to stable..."
    local tag="windows-sign-in-v$VERSION" commit dir amd64_path arm64_path
    if [[ "$SKIP_PR_AND_TAG_PUSH" != "1" ]]; then
        prompt "A tag will be pushed to trigger a Github Action to build and sign windows-sign-in."
        pushd "$GIT_REPOSITORY_DIRECTORY"
        git tag "$tag"
        git push origin "$tag"
        popd
    fi
    commit=$(resolve_commit "refs/tags/$tag")
    dir="$ARTIFACTS_DOWNLOAD_DIRECTORY/windows-sign-in"
    mkdir -p "$dir"
    "$GO_TOOLS_DIRECTORY/download-artifacts" windows-sign-in \
        --git-tag "$tag" \
        --git-commit "$commit" \
        --output-directory "$dir" \
        --github-username "$GITHUB_USERNAME" --github-api-token "$GITHUB_TOKEN" \
        --retry
    amd64_path="$dir/windows/windows-sign-in.tar.gz"
    arm64_path="$dir/windows-arm64/windows-sign-in.tar.gz"
    check_windows_sign_in_arch "$amd64_path" 6486 amd64
    check_windows_sign_in_arch "$arm64_path" 64aa arm64
    pushd "$TUF_DIRECTORY"
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$amd64_path" --platform windows --name windows-sign-in --version "$VERSION" -t stable
    "$GIT_REPOSITORY_DIRECTORY/build/fleetctl" updates add --target "$arm64_path" --platform windows-arm64 --name windows-sign-in --version "$VERSION" -t stable
    popd
}

# Both archives pass the other checks when swapped, so read each binary's PE machine type.
check_windows_sign_in_arch () {
    local archive=$1 want=$2 arch=$3 dir file offset bytes
    dir=$(mktemp -d)
    if ! tar -xzf "$archive" -C "$dir" windows-sign-in/fleet_credential_provider.dll windows-sign-in/fleet-sign-in-view.exe; then
        rm -rf "$dir"
        echo "'$archive' must hold windows-sign-in/fleet_credential_provider.dll and windows-sign-in/fleet-sign-in-view.exe."
        exit 1
    fi
    for file in fleet_credential_provider.dll fleet-sign-in-view.exe; do
        # PE offset (little-endian) at 0x3C, then "PE\0\0" and the machine type: 64 86 for amd64, 64 aa for arm64.
        read -r -a bytes <<< "$(od -An -tu1 -j60 -N4 "$dir/windows-sign-in/$file")"
        offset=$(( ${bytes[0]:-0} + ${bytes[1]:-0} * 256 + ${bytes[2]:-0} * 65536 + ${bytes[3]:-0} * 16777216 ))
        if [[ $(od -An -tx1 -j"$offset" -N6 "$dir/windows-sign-in/$file" | tr -d ' \n') != "50450000$want" ]]; then
            rm -rf "$dir"
            echo "$file in '$archive' isn't a Windows $arch binary."
            exit 1
        fi
    done
    rm -rf "$dir"
}

print_reminder

if [[ $ACTION == "release-to-edge" ]]; then
    trap clean_up EXIT
    setup
    fleetctl_version_check
    pull_from_staging
    release_to_edge
    push_to_staging
elif [[ $ACTION == "promote-edge-to-stable" ]]; then
    trap clean_up EXIT
    setup
    fleetctl_version_check
    pull_from_staging
    promote_edge_to_stable
    push_to_staging
elif [[ $ACTION == "release-swiftDialog-to-stable" ]]; then
    if [[ -z $SWIFT_DIALOG_PATH ]]; then
        echo "Missing $SWIFT_DIALOG_PATH"
        exit 1
    fi

    if [ ! -f "$SWIFT_DIALOG_PATH" ]; then
        echo "Path SWIFT_DIALOG_PATH='$SWIFT_DIALOG_PATH' does not exist or is not accessible."
    fi
    prompt "Using $SWIFT_DIALOG_PATH"

    trap clean_up EXIT
    setup
    fleetctl_version_check
    pull_from_staging
    release_swiftDialog_to_stable
    push_to_staging
elif [[ $ACTION == "release-windows-sign-in-to-stable" ]]; then
    for var in VERSION GITHUB_USERNAME GITHUB_TOKEN_1PASSWORD_PATH; do
        if [[ -z ${!var} ]]; then
            echo "Missing $var"
            exit 1
        fi
    done

    trap clean_up EXIT
    setup
    fleetctl_version_check
    pull_from_staging
    release_windows_sign_in_to_stable
    push_to_staging
elif [[ $ACTION == "update-timestamp" ]]; then
    trap clean_up EXIT
    setup
    fleetctl_version_check
    pull_from_staging
    update_timestamp
    push_to_staging
elif [[ $ACTION == "release-to-production" ]]; then
    release_to_production
elif [[ $ACTION == "create-fleetd-release-pr" ]]; then
    create_fleetd_release_pr
elif [[ $ACTION == "update-osquery-schema" ]]; then
    update_osquery_schema_and_flags "$VERSION"
else
    echo "Unsupported action: $ACTION"
    exit 1
fi
