#pragma once

#include <functional>
#include <map>
#include <utility>
#include <vector>

#include "media.h"
#include "ocr.h"

namespace vsr {

using FrameBoxes = std::map<int, std::vector<OcrBox>>;
using FrameRange = std::pair<int, int>;

int sample_step(double fps);
FrameBoxes find_subtitle_frames(FrameReader& reader, int64_t frame_count, int sample,
                                const OcrBox& area, TextDetector& detector,
                                const std::function<void(int64_t)>& progress);
std::vector<FrameRange> continuous_ranges(const FrameBoxes& frames);
std::vector<FrameRange> continuous_ranges_same_mask(const FrameBoxes& frames);
std::vector<FrameRange> expand_frame_ranges(std::vector<FrameRange> ranges, int backward, int forward);
std::vector<FrameRange> filter_and_merge_intervals(std::vector<FrameRange> intervals, int target_length);
std::vector<FrameRange> split_range_by_scene(std::vector<FrameRange> intervals, std::vector<int> points);

} // namespace vsr
