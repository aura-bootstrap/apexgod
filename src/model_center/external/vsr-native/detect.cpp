#include "detect.h"

#include <algorithm>
#include <cstdlib>

#include <opencv2/imgproc.hpp>

namespace vsr {
namespace {

constexpr int kToleranceX = 20;
constexpr int kToleranceY = 20;

bool similar(const OcrBox& a, const OcrBox& b) {
    return std::abs(a.xmin - b.xmin) <= kToleranceX && std::abs(a.xmax - b.xmax) <= kToleranceX &&
           std::abs(a.ymin - b.ymin) <= kToleranceY && std::abs(a.ymax - b.ymax) <= kToleranceY;
}

void unify_regions(FrameBoxes& frames) {
    if (frames.empty()) return;
    auto last = frames.begin();
    for (auto it = std::next(frames.begin()); it != frames.end(); ++it) {
        std::vector<OcrBox> unified;
        unified.reserve(it->second.size());
        for (size_t i = 0; i < it->second.size(); ++i) {
            if (i < last->second.size() && similar(it->second[i], last->second[i])) {
                unified.push_back(last->second[i]);
            } else {
                unified.push_back(it->second[i]);
            }
        }
        it->second = std::move(unified);
        last = it;
    }
}

} // namespace

int sample_step(double fps) {
    if (fps >= 60) return 4;
    if (fps >= 30) return 3;
    return 2;
}

FrameBoxes find_subtitle_frames(FrameReader& reader, int64_t frame_count, int sample,
                                const OcrBox& area, TextDetector& detector,
                                const std::function<void(int64_t)>& progress) {
    FrameBoxes sampled;
    int current = 0;
    std::vector<uint8_t> bytes;
    while (reader.read(bytes)) {
        ++current;
        if ((current - 1) % sample == 0 || sample <= 1) {
            cv::Mat view(area.ymax, area.xmax, CV_8UC3, bytes.data());
            std::vector<OcrBox> boxes = detector.detect(view);
            std::vector<OcrBox> kept;
            for (const auto& box : boxes) {
                if (area.xmin <= box.xmin && box.xmax <= area.xmax && area.ymin <= box.ymin && box.ymax <= area.ymax) {
                    kept.push_back(box);
                }
            }
            if (!kept.empty()) sampled[current] = std::move(kept);
        }
        progress(current);
    }
    FrameBoxes filled;
    int previous = 0;
    const int max_gap = sample * 2;
    for (const auto& [frame_no, boxes] : sampled) {
        if (previous != 0) {
            filled[previous] = sampled[previous];
            if (frame_no - previous <= max_gap) {
                for (int f = previous + 1; f < frame_no; ++f) filled[f] = sampled[previous];
            }
        }
        previous = frame_no;
    }
    if (previous != 0) filled[previous] = sampled[previous];
    unify_regions(filled);
    FrameBoxes result;
    for (auto& [frame_no, boxes] : filled) {
        if (!boxes.empty()) result[frame_no] = std::move(boxes);
    }
    (void)frame_count;
    return result;
}

std::vector<FrameRange> continuous_ranges(const FrameBoxes& frames) {
    std::vector<FrameRange> ranges;
    if (frames.empty()) return ranges;
    int start = frames.begin()->first;
    int previous = start;
    for (const auto& [frame_no, boxes] : frames) {
        if (frame_no == start) continue;
        if (frame_no - previous != 1) {
            ranges.emplace_back(start, previous);
            start = frame_no;
        }
        previous = frame_no;
    }
    ranges.emplace_back(start, previous);
    return ranges;
}

std::vector<FrameRange> continuous_ranges_same_mask(const FrameBoxes& frames) {
    std::vector<FrameRange> ranges;
    if (frames.empty()) return ranges;
    int start = frames.begin()->first;
    int previous = start;
    const std::vector<OcrBox>* previous_boxes = &frames.begin()->second;
    for (const auto& [frame_no, boxes] : frames) {
        if (frame_no == start) continue;
        if (frame_no - previous != 1 || boxes != *previous_boxes) {
            ranges.emplace_back(start, previous);
            start = frame_no;
        }
        previous = frame_no;
        previous_boxes = &boxes;
    }
    ranges.emplace_back(start, previous);
    return ranges;
}

std::vector<FrameRange> expand_frame_ranges(std::vector<FrameRange> ranges, int backward, int forward) {
    if (ranges.empty()) return {};
    std::sort(ranges.begin(), ranges.end());
    std::vector<FrameRange> expanded;
    for (size_t i = 0; i < ranges.size(); ++i) {
        auto [start, end] = ranges[i];
        int new_start = std::max(1, start - backward);
        int new_end = end + forward;
        if (i + 1 < ranges.size()) {
            int next_start = ranges[i + 1].first;
            if (new_end >= next_start) {
                if (next_start - end == 1) {
                    new_end = end;
                } else {
                    new_end = std::min(new_end, next_start - 1);
                }
            }
        }
        if (!expanded.empty() && new_start <= expanded.back().second) {
            new_start = expanded.back().second + 1;
        }
        if (new_start <= new_end) {
            expanded.emplace_back(new_start, new_end);
        } else {
            expanded.emplace_back(start, end);
        }
    }
    return expanded;
}

std::vector<FrameRange> filter_and_merge_intervals(std::vector<FrameRange> intervals, int target_length) {
    if (intervals.empty()) return {};
    std::sort(intervals.begin(), intervals.end());
    std::vector<FrameRange> expanded;
    for (size_t i = 0; i < intervals.size(); ++i) {
        auto [start, end] = intervals[i];
        if (start == end) {
            int prev_end = expanded.empty() ? INT_MIN : expanded.back().second;
            int next_start = i + 1 < intervals.size() ? intervals[i + 1].first : INT_MAX;
            int half = (target_length - 1) / 2;
            long long new_start = std::max<long long>(start - half, static_cast<long long>(prev_end) + 1);
            long long new_end = std::min<long long>(start + half, static_cast<long long>(next_start) - 1);
            if (new_end < new_start) {
                new_start = start;
                new_end = start;
            }
            expanded.emplace_back(static_cast<int>(new_start), static_cast<int>(new_end));
        } else {
            expanded.emplace_back(start, end);
        }
    }
    std::vector<FrameRange> merged = {expanded[0]};
    for (size_t i = 1; i < expanded.size(); ++i) {
        auto [start, end] = expanded[i];
        auto& last = merged.back();
        int last_len = last.second - last.first + 1;
        int cur_len = end - start + 1;
        if ((start <= last.second || start == last.second + 1) && (cur_len < target_length || last_len < target_length)) {
            last.second = std::max(last.second, end);
        } else {
            merged.emplace_back(start, end);
        }
    }
    return merged;
}

std::vector<FrameRange> split_range_by_scene(std::vector<FrameRange> intervals, std::vector<int> points) {
    std::sort(points.begin(), points.end());
    std::vector<FrameRange> result;
    for (auto [start, end] : intervals) {
        for (int point : points) {
            if (point < start || point > end) continue;
            if (start < point) result.emplace_back(start, point - 1);
            start = point;
        }
        result.emplace_back(start, end);
    }
    return result;
}

} // namespace vsr
