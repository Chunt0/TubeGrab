#!/usr/bin/env bash
# Essentia's Discogs-EffNet and its heads (CLAP and MERT come from Hugging Face on first use).
set -euo pipefail
cd "$(dirname "$0")" && mkdir -p models && cd models
B=https://essentia.upf.edu/models
get() { [ -s "$(basename "$1")" ] || curl -sfLO "$1"; }
get $B/feature-extractors/discogs-effnet/discogs-effnet-bs64-1.pb
get $B/feature-extractors/discogs-effnet/discogs-effnet-bs64-1.json
for h in genre_discogs400/genre_discogs400 mtg_jamendo_moodtheme/mtg_jamendo_moodtheme mtg_jamendo_instrument/mtg_jamendo_instrument \
         mood_aggressive/mood_aggressive mood_happy/mood_happy mood_party/mood_party mood_relaxed/mood_relaxed mood_sad/mood_sad \
         mood_acoustic/mood_acoustic mood_electronic/mood_electronic danceability/danceability voice_instrumental/voice_instrumental \
         gender/gender approachability/approachability_regression engagement/engagement_regression; do
    get "$B/classification-heads/$h-discogs-effnet-1.pb"
    get "$B/classification-heads/$h-discogs-effnet-1.json"
done
echo "models in $(pwd)"
