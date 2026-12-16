#pragma once

#include <filesystem>
#include <vector>

#include <opencv2/core.hpp>
#include <torch/script.h>

#include "ocr.h"

namespace vsr {

struct InpaintArea {
    int ymin = 0;
    int ymax = 0;
    int xmin = 0;
    int xmax = 0;
    bool operator==(const InpaintArea& other) const {
        return ymin == other.ymin && ymax == other.ymax && xmin == other.xmin && xmax == other.xmax;
    }
};

cv::Mat create_mask(int height, int width, const std::vector<OcrBox>& boxes);
std::vector<InpaintArea> inpaint_areas(int width, int height, int band_height, const cv::Mat& mask, int multiple = 1);
std::vector<std::vector<int>> batch_generator(int sample_count, int max_batch_size);

class LamaInpaint {
public:
    LamaInpaint(const std::filesystem::path& model, const torch::Device& device);
    std::vector<cv::Mat> operator()(const std::vector<cv::Mat>& frames, const cv::Mat& mask);
    cv::Mat inpaint_single(const cv::Mat& frame, const cv::Mat& mask);
private:
    torch::jit::Module module_;
    torch::Device device_;
};

class SttnInpaint {
public:
    SttnInpaint(const std::filesystem::path& model, const torch::Device& device, bool auto_mode);
    std::vector<cv::Mat> operator()(const std::vector<cv::Mat>& frames, const cv::Mat& mask);
private:
    std::vector<cv::Mat> inpaint_clip(const std::vector<cv::Mat>& frames, const std::vector<cv::Mat>& masks);
    torch::jit::Module module_;
    torch::Device device_;
    bool auto_mode_;
    int model_width_;
    int model_height_;
};

std::vector<cv::Mat> opencv_inpaint(const std::vector<cv::Mat>& frames, const cv::Mat& mask);

} // namespace vsr
