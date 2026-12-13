# The chord HMM decoder from Music X Lab's ISMIR2019-Large-Vocabulary-Chord-Recognition
# (extractors/xhmm_ismir.py, MIT licence: see LICENSE in this folder), as ChordFormer's
# chord_recognition.py uses it: every frame may change chord (no beat constraint),
# diff_trans_penalty 30. Only the parts that path uses are kept; the arithmetic is unchanged.

from importlib import resources

import numpy as np

from .complex_chord import NUM_TO_ABS_SCALE, Chord, shift_complex_chord_array

VOCABULARIES = ("submission", "ismir2017", "extended", "full")


def chord_list(name: str) -> list[str]:
    text = resources.files(__package__).joinpath("chord_lists", f"{name}_chord_list.txt").read_text()
    return [line.strip() for line in text.splitlines()]


class XHMMDecoder:
    def __init__(self, vocabulary="submission", diff_trans_penalty=30.0, use_bass=True, use_7=True, use_extended=True):
        self.diff_trans_penalty = diff_trans_penalty
        self.use_bass = use_bass
        self.use_7 = use_7
        self.use_extended = use_extended
        pool = {}
        for chord_name in chord_list(vocabulary):
            if "/" in chord_name and not self.use_bass:
                continue
            if ":" in chord_name:
                tokens = chord_name.split(":")
                assert tokens[0] == "C"
                array = Chord(chord_name).to_numpy()
                if -2 in array:
                    continue
                for shift in range(12):
                    shift_name = "%s:%s" % (NUM_TO_ABS_SCALE[shift], tokens[1])
                    shift_array = tuple(int(x) for x in shift_complex_chord_array(array, shift))
                    if shift_array in pool:
                        continue
                    pool[shift_array] = shift_name
        self.known_chord_array = [((0, -1, -1, -1, -1, -1), "N")] + list(pool.items())

    def get_chord_tag_obs(self, prob_list):
        suffix_probs = [None] * 4
        (prob_triad, prob_bass, suffix_probs[0], suffix_probs[1], suffix_probs[2], suffix_probs[3]) = prob_list
        result_names = []
        result_array = []
        for array, name in self.known_chord_array:
            if all(prob_list[i] is None or array[i] < prob_list[i].shape[-1] for i in range(6)):
                assert array[0] >= 0
                result_names.append(name)
                result_array.append(list(array))
        result_array = np.array(result_array, dtype=int)
        result_array[:, 1] += 1  # bass adjust
        result_logprob = np.log(prob_triad[:, result_array[:, 0]])
        bass_collect = result_array[:, 1] >= 0
        if self.use_bass:
            result_logprob[:, bass_collect] += np.log(prob_bass[:, result_array[bass_collect, 1]])
        for i in range(4):
            if (i == 0 and self.use_7) or (i > 0 and self.use_extended):
                suffix_collect = result_array[:, i + 2] >= 0
                roots = (result_array[:, 0] - 1) % 12
                if len(suffix_probs[i].shape) == 3:
                    result_logprob[:, suffix_collect] += np.log(
                        suffix_probs[i][:, roots[suffix_collect], result_array[suffix_collect, i + 2]])
                else:
                    result_logprob[:, suffix_collect] += np.log(suffix_probs[i][:, result_array[suffix_collect, i + 2]])
        return result_names, result_logprob

    def decode(self, prob_list):
        """Viterbi over the vocabulary: one chord name per frame."""
        result_names, result_logprob = self.get_chord_tag_obs(prob_list)
        n_frame, n_chord = result_logprob.shape
        dp = np.zeros_like(result_logprob)
        dp[0, 1:] -= np.inf
        dp_max_at = np.zeros(n_frame, dtype=int)
        pre = np.zeros_like(result_logprob, dtype=int)
        dp[0, :] += result_logprob[0, :]
        dp_max_at[0] = np.argmax(dp[0, :])
        pre[0, :] = -1
        every = np.arange(n_chord)
        for t in range(1, n_frame):
            same_trans = dp[t - 1, :]
            diff_trans = dp[t - 1, dp_max_at[t - 1]] - self.diff_trans_penalty
            use_same_trans = same_trans > diff_trans
            dp[t, :] = np.maximum(diff_trans, same_trans) + result_logprob[t, :]
            pre[t, :] = dp_max_at[t - 1]
            pre[t, use_same_trans] = every[use_same_trans]
            dp_max_at[t] = np.argmax(dp[t, :])
        decode_ids = [0] * n_frame
        decode_ids[-1] = dp_max_at[-1]
        for t in range(n_frame - 2, -1, -1):
            decode_ids[t] = pre[t + 1, decode_ids[t + 1]]
        return [result_names[i] for i in decode_ids]

    def segments(self, prob_list, frame_seconds):
        """[(start, end, label)] with consecutive equal frames merged."""
        tags = self.decode(prob_list)
        out, last = [], 0
        for i in range(len(tags)):
            if i + 1 == len(tags) or tags[i + 1] != tags[i]:
                out.append((last * frame_seconds, (i + 1) * frame_seconds, tags[i]))
                last = i + 1
        return out
