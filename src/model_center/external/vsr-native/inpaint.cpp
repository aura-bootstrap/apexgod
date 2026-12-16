#include "inpaint.h"

#include <algorithm>
#include <cmath>
#include <fstream>
#include <stdexcept>

#include <opencv2/imgproc.hpp>
#include <opencv2/photo.hpp>

#include "job.h"

namespace vsr {
namespace {

constexpr int kMaskGrow = 10;
constexpr int kMinIslandArea = 10;
constexpr int kNeighborStride = 5;
constexpr int kRefLength = 10;

torch::jit::Module load_module(const std::filesystem::path& path, const torch::Device& device) {
    std::ifstream stream(path, std::ios::binary);
    if (!stream) throw JobError("model_not_found");
    return torch::jit::load(stream, device);
}

struct Island {
    int top = 0;
    int bottom = 0;
    int center_y = 0;
};

torch::Tensor to_chw_float(const cv::Mat& bgr, bool bgr_to_rgb, bool normalize_signed) {
    cv::Mat converted;
    if (bgr_to_rgb) {
        cv::cvtColor(bgr, converted, cv::COLOR_BGR2RGB);
    } else {
        converted = bgr;
    }
    torch::Tensor tensor = torch::from_blob(converted.data, {converted.rows, converted.cols, 3},
                                            torch::TensorOptions().dtype(torch::kUInt8));
    tensor = tensor.permute({2, 0, 1}).to(torch::kFloat32).div(255.0).contiguous();
    if (normalize_signed) tensor = tensor.mul(2.0).sub(1.0);
    return tensor.clone();
}

cv::Mat to_bgr_image(const torch::Tensor& chw, bool rgb_to_bgr) {
    torch::Tensor cpu = chw.detach().to(torch::kCPU).to(torch::kFloat32).clamp(0.0, 1.0).mul(255.0)
                            .to(torch::kUInt8).permute({1, 2, 0}).contiguous();
    cv::Mat image(static_cast<int>(cpu.size(0)), static_cast<int>(cpu.size(1)), CV_8UC3);
    std::memcpy(image.data, cpu.data_ptr(), static_cast<size_t>(cpu.numel()));
    if (rgb_to_bgr) {
        cv::Mat swapped;
        cv::cvtColor(image, swapped, cv::COLOR_BGR2RGB);
        return swapped;
    }
    return image;
}

torch::Tensor symmetric_pad(const torch::Tensor& chw, int modulo) {
    const int height = static_cast<int>(chw.size(1));
    const int width = static_cast<int>(chw.size(2));
    const int out_h = (height + modulo - 1) / modulo * modulo;
    const int out_w = (width + modulo - 1) / modulo * modulo;
    if (out_h == height && out_w == width) return chw;
    auto index = [](int i, int n) {
        if (n == 1) return 0;
        int period = 2 * n;
        int m = ((i % period) + period) % period;
        return m < n ? m : period - 1 - m;
    };
    std::vector<int64_t> rows(out_h), cols(out_w);
    for (int i = 0; i < out_h; ++i) rows[i] = index(i, height);
    for (int i = 0; i < out_w; ++i) cols[i] = index(i, width);
    torch::Tensor row_index = torch::tensor(rows, torch::TensorOptions().dtype(torch::kLong)).to(chw.device());
    torch::Tensor col_index = torch::tensor(cols, torch::TensorOptions().dtype(torch::kLong)).to(chw.device());
    return chw.index_select(1, row_index).index_select(2, col_index);
}

} // namespace

cv::Mat create_mask(int height, int width, const std::vector<OcrBox>& boxes) {
    cv::Mat mask = cv::Mat::zeros(height, width, CV_8UC1);
    for (const auto& box : boxes) {
        int x1 = std::max(0, box.xmin - kMaskGrow);
        int y1 = std::max(0, box.ymin - kMaskGrow);
        int x2 = box.xmax + kMaskGrow;
        int y2 = box.ymax + kMaskGrow;
        cv::rectangle(mask, cv::Point(x1, y1), cv::Point(x2, y2), cv::Scalar(255), cv::FILLED);
    }
    return mask;
}

std::vector<InpaintArea> inpaint_areas(int width, int height, int band_height, const cv::Mat& mask, int multiple) {
    std::vector<InpaintArea> areas;
    if (cv::countNonZero(mask) == 0) return areas;
    cv::Mat binary = mask > 0;
    cv::Mat labels, stats, centroids;
    int count = cv::connectedComponentsWithStats(binary, labels, stats, centroids, 8);
    std::vector<Island> islands;
    for (int i = 1; i < count; ++i) {
        int area = stats.at<int>(i, cv::CC_STAT_AREA);
        if (area < kMinIslandArea) continue;
        Island island;
        island.top = stats.at<int>(i, cv::CC_STAT_TOP);
        island.bottom = island.top + stats.at<int>(i, cv::CC_STAT_HEIGHT);
        island.center_y = static_cast<int>(centroids.at<double>(i, 1));
        islands.push_back(island);
    }
    if (islands.empty()) return areas;
    std::stable_sort(islands.begin(), islands.end(), [](const Island& a, const Island& b) { return a.center_y < b.center_y; });
    std::vector<std::vector<Island>> groups;
    groups.push_back({islands[0]});
    auto group_min = [](const std::vector<Island>& group) {
        int value = group[0].top;
        for (const auto& island : group) value = std::min(value, island.top);
        return value;
    };
    auto group_max = [](const std::vector<Island>& group) {
        int value = group[0].bottom;
        for (const auto& island : group) value = std::max(value, island.bottom);
        return value;
    };
    for (size_t i = 1; i < islands.size(); ++i) {
        auto& current = groups.back();
        int min_y = group_min(current);
        int max_y = group_max(current);
        int new_min = std::min(min_y, islands[i].top);
        int new_max = std::max(max_y, islands[i].bottom);
        bool connected = true;
        if (max_y < islands[i].top) {
            connected = cv::countNonZero(binary(cv::Rect(0, max_y, width, islands[i].top - max_y))) > 0;
        }
        if (new_max - new_min <= band_height && connected) {
            current.push_back(islands[i]);
        } else {
            groups.push_back({islands[i]});
        }
    }
    const int half = band_height / 2;
    for (const auto& group : groups) {
        int min_y = group_min(group);
        int max_y = group_max(group);
        int center_y = 0;
        for (const auto& island : group) center_y += island.center_y;
        center_y /= static_cast<int>(group.size());
        int ymin = std::max(0, center_y - half);
        int ymax = ymin + band_height;
        if (ymax > height) {
            ymax = height;
            ymin = std::max(0, height - band_height);
        }
        if (ymin > min_y || ymax < max_y) {
            if (max_y - min_y <= band_height) {
                ymin = min_y;
                ymax = ymin + band_height;
                if (ymax > height) {
                    ymax = height;
                    ymin = std::max(0, height - band_height);
                }
            } else {
                int island_center = (min_y + max_y) / 2;
                ymin = std::max(0, island_center - half);
                ymax = ymin + band_height;
                if (ymax > height) {
                    ymax = height;
                    ymin = std::max(0, height - band_height);
                }
            }
        }
        InpaintArea area{ymin, ymax, 0, width};
        if (multiple > 1) {
            int region_height = area.ymax - area.ymin;
            int remainder = region_height % multiple;
            if (remainder != 0) {
                int adjust = multiple - remainder;
                double center_y = (area.ymin + area.ymax) / 2.0;
                if (area.ymin - adjust / 2.0 >= 0 && area.ymax + adjust / 2.0 <= height) {
                    area.ymin = static_cast<int>(center_y - region_height / 2.0 - adjust / 2.0);
                    area.ymax = static_cast<int>(center_y + region_height / 2.0 + adjust / 2.0);
                } else if (region_height > multiple) {
                    area.ymin = static_cast<int>(center_y - (region_height - remainder) / 2.0);
                    area.ymax = static_cast<int>(center_y + (region_height - remainder) / 2.0);
                } else {
                    if (area.ymax + adjust <= height) {
                        area.ymax += adjust;
                    } else if (area.ymin - adjust >= 0) {
                        area.ymin -= adjust;
                    } else if (region_height > multiple) {
                        area.ymax = area.ymin + region_height - remainder;
                    }
                }
            }
            int region_width = area.xmax - area.xmin;
            int remainder_w = region_width % multiple;
            if (remainder_w != 0) {
                double center_x = (area.xmin + area.xmax) / 2.0;
                area.xmin = static_cast<int>(center_x - (region_width - remainder_w) / 2.0);
                area.xmax = static_cast<int>(center_x + (region_width - remainder_w) / 2.0);
            }
        }
        if (std::find(areas.begin(), areas.end(), area) == areas.end()) {
            areas.push_back(area);
        }
    }
    return areas;
}

std::vector<std::vector<int>> batch_generator(int sample_count, int max_batch_size) {
    std::vector<std::vector<int>> batches;
    if (sample_count <= 0) return batches;
    int batch_size = std::max(1, max_batch_size);
    while (sample_count % batch_size < batch_size / 2.0 && batch_size > 1) {
        --batch_size;
    }
    int num_batches = sample_count / batch_size;
    for (int i = 0; i < num_batches; ++i) {
        std::vector<int> batch;
        for (int j = 0; j < batch_size; ++j) batch.push_back(i * batch_size + j);
        batches.push_back(std::move(batch));
    }
    int last_start = num_batches * batch_size;
    if (last_start < sample_count) {
        std::vector<int> batch;
        for (int i = last_start; i < sample_count; ++i) batch.push_back(i);
        batches.push_back(std::move(batch));
    }
    return batches;
}

LamaInpaint::LamaInpaint(const std::filesystem::path& model, const torch::Device& device) : device_(device) {
    try {
        module_ = load_module(model, device_);
        module_.eval();
    } catch (const c10::Error& error) {
        throw JobError(("lama_model_load_failed " + std::string(error.what())).c_str());
    }
}

cv::Mat LamaInpaint::inpaint_single(const cv::Mat& frame, const cv::Mat& mask) {
    std::vector<cv::Mat> frames = {frame};
    cv::Mat full_mask = mask;
    auto output = (*this)(frames, full_mask);
    return output[0];
}

std::vector<cv::Mat> LamaInpaint::operator()(const std::vector<cv::Mat>& frames, const cv::Mat& mask) {
    if (frames.empty()) return {};
    const int height = frames[0].rows;
    const int width = frames[0].cols;
    const int band_height = width * 3 / 16;
    std::vector<InpaintArea> areas = inpaint_areas(width, height, band_height, mask);
    std::vector<cv::Mat> result;
    for (const auto& frame : frames) result.push_back(frame.clone());
    for (const auto& area : areas) {
        std::vector<cv::Mat> comps(frames.size());
        for (size_t start = 0; start < frames.size(); start += 4) {
            size_t end = std::min(start + 4, frames.size());
            std::vector<torch::Tensor> images, masks;
            for (size_t i = start; i < end; ++i) {
                cv::Mat crop = frames[i](cv::Rect(0, area.ymin, width, area.ymax - area.ymin));
                cv::Mat mask_crop = mask(cv::Rect(0, area.ymin, width, area.ymax - area.ymin));
                images.push_back(symmetric_pad(to_chw_float(crop, false, false), 8));
                torch::Tensor mask_tensor = torch::from_blob(mask_crop.data, {1, mask_crop.rows, mask_crop.cols},
                                                             torch::TensorOptions().dtype(torch::kUInt8))
                                                .to(torch::kFloat32).div(255.0).clone();
                masks.push_back(symmetric_pad(mask_tensor, 8));
            }
            torch::Tensor image_batch = torch::stack(images).to(device_);
            torch::Tensor mask_batch = (torch::stack(masks).to(device_) > 0).to(torch::kFloat32);
            torch::NoGradGuard no_grad;
            torch::Tensor output;
            try {
                output = module_.forward({image_batch, mask_batch}).toTensor();
            } catch (const c10::Error& error) {
                throw JobError(("lama_inference_failed " + std::string(error.what())).c_str());
            }
            for (size_t i = 0; i < end - start; ++i) {
                torch::Tensor item = output[static_cast<int64_t>(i)].slice(1, 0, area.ymax - area.ymin).slice(2, 0, width);
                comps[start + i] = to_bgr_image(item, false);
            }
        }
        for (size_t j = 0; j < frames.size(); ++j) {
            comps[j].copyTo(result[j](cv::Rect(0, area.ymin, width, area.ymax - area.ymin)));
        }
    }
    return result;
}

SttnInpaint::SttnInpaint(const std::filesystem::path& model, const torch::Device& device, bool auto_mode)
    : device_(device), auto_mode_(auto_mode), model_width_(auto_mode ? 640 : 432), model_height_(auto_mode ? 120 : 240) {
    try {
        module_ = load_module(model, device_);
        module_.eval();
    } catch (const c10::Error& error) {
        throw JobError(("sttn_model_load_failed " + std::string(error.what())).c_str());
    }
}

std::vector<cv::Mat> SttnInpaint::inpaint_clip(const std::vector<cv::Mat>& frames, const std::vector<cv::Mat>& masks) {
    const int length = static_cast<int>(frames.size());
    std::vector<cv::Mat> comp_frames(length);
    std::vector<char> filled(length, 0);
    std::vector<torch::Tensor> frame_tensors(length), mask_tensors(length);
    for (int i = 0; i < length; ++i) {
        frame_tensors[i] = to_chw_float(frames[i], true, true);
        if (!auto_mode_) {
            mask_tensors[i] = torch::from_blob(masks[i].data, {1, masks[i].rows, masks[i].cols},
                                               torch::TensorOptions().dtype(torch::kUInt8))
                                  .to(torch::kFloat32).div(255.0).gt(0.5).to(torch::kFloat32).clone();
        }
    }
    torch::NoGradGuard no_grad;
    for (int f = 0; f < length; f += kNeighborStride) {
        std::vector<int64_t> neighbor;
        for (int i = std::max(0, f - kNeighborStride); i < std::min(length, f + kNeighborStride + 1); ++i) neighbor.push_back(i);
        std::vector<int64_t> selection = neighbor;
        for (int i = 0; i < length; i += kRefLength) {
            if (std::find(neighbor.begin(), neighbor.end(), i) == neighbor.end()) selection.push_back(i);
        }
        std::vector<torch::Tensor> selected_frames, selected_masks;
        for (int64_t index : selection) {
            selected_frames.push_back(frame_tensors[static_cast<size_t>(index)]);
            if (!auto_mode_) selected_masks.push_back(mask_tensors[static_cast<size_t>(index)]);
        }
        torch::Tensor input = torch::stack(selected_frames).to(device_);
        torch::Tensor output;
        try {
            if (auto_mode_) {
                output = module_.forward({input}).toTensor();
            } else {
                torch::Tensor mask_input = torch::stack(selected_masks).to(device_);
                output = module_.forward({input, mask_input}).toTensor();
            }
        } catch (const c10::Error& error) {
            throw JobError(("sttn_inference_failed " + std::string(error.what())).c_str());
        }
        for (size_t i = 0; i < neighbor.size(); ++i) {
            int idx = static_cast<int>(neighbor[i]);
            torch::Tensor pred = output[static_cast<int64_t>(i)].add(1.0).div(2.0);
            cv::Mat image = to_bgr_image(pred, false);
            if (!auto_mode_) {
                cv::Mat binary = masks[idx] > 0;
                cv::Mat merged = frames[idx].clone();
                image.copyTo(merged, binary);
                image = merged;
            }
            if (!filled[idx]) {
                comp_frames[idx] = image;
                filled[idx] = 1;
            } else {
                cv::Mat blended;
                cv::addWeighted(comp_frames[idx], 0.5, image, 0.5, 0.0, blended);
                comp_frames[idx] = blended;
            }
        }
    }
    return comp_frames;
}

std::vector<cv::Mat> SttnInpaint::operator()(const std::vector<cv::Mat>& frames, const cv::Mat& mask) {
    if (frames.empty()) return {};
    const int height = frames[0].rows;
    const int width = frames[0].cols;
    cv::Mat normalized;
    if (auto_mode_) {
        cv::threshold(mask, normalized, 127, 1, cv::THRESH_BINARY);
    } else {
        normalized = mask;
    }
    const int band_height = auto_mode_ ? width * 3 / 16 : (height > width ? height * 5 / 9 : width * 5 / 18);
    std::vector<InpaintArea> areas = inpaint_areas(width, height, band_height, normalized);
    std::vector<cv::Mat> result;
    for (const auto& frame : frames) result.push_back(frame.clone());
    for (const auto& area : areas) {
        std::vector<cv::Mat> scaled_frames(frames.size()), scaled_masks(frames.size());
        for (size_t j = 0; j < frames.size(); ++j) {
            cv::Rect roi(0, area.ymin, width, area.ymax - area.ymin);
            cv::resize(frames[j](roi), scaled_frames[j], cv::Size(model_width_, model_height_));
            if (!auto_mode_) {
                cv::resize(normalized(roi), scaled_masks[j], cv::Size(model_width_, model_height_));
            }
        }
        std::vector<cv::Mat> comps = inpaint_clip(scaled_frames, scaled_masks);
        for (size_t j = 0; j < frames.size(); ++j) {
            cv::Mat comp;
            cv::resize(comps[j], comp, cv::Size(width, band_height));
            cv::Mat swapped;
            cv::cvtColor(comp, swapped, cv::COLOR_BGR2RGB);
            cv::Rect roi(0, area.ymin, width, area.ymax - area.ymin);
            if (auto_mode_) {
                cv::Mat mask_area = normalized(roi);
                cv::Mat target = result[j](roi);
                cv::Mat blended = target.clone();
                swapped.copyTo(blended, mask_area);
                blended.copyTo(target);
            } else {
                swapped.copyTo(result[j](roi));
            }
        }
    }
    return result;
}

std::vector<cv::Mat> opencv_inpaint(const std::vector<cv::Mat>& frames, const cv::Mat& mask) {
    std::vector<cv::Mat> result;
    result.reserve(frames.size());
    for (const auto& frame : frames) {
        cv::Mat output;
        cv::inpaint(frame, mask, output, 3, cv::INPAINT_TELEA);
        result.push_back(output);
    }
    return result;
}

} // namespace vsr
