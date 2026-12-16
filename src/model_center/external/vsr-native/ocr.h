#pragma once

#include <filesystem>
#include <vector>

#include <opencv2/core.hpp>

namespace vsr {

struct OcrBox {
    int xmin = 0;
    int xmax = 0;
    int ymin = 0;
    int ymax = 0;
    bool operator==(const OcrBox& other) const {
        return xmin == other.xmin && xmax == other.xmax && ymin == other.ymin && ymax == other.ymax;
    }
};

// PP-OCRv5 detection only: preprocessing, ONNX Runtime inference and the DB
// post-processing chain that produces PaddleOCR-compatible dt_polys ordering.
class TextDetector {
public:
    explicit TextDetector(const std::filesystem::path& model);
    ~TextDetector();
    TextDetector(const TextDetector&) = delete;
    TextDetector& operator=(const TextDetector&) = delete;
    std::vector<OcrBox> detect(const cv::Mat& bgr);
private:
    struct Impl;
    Impl* impl_ = nullptr;
};

} // namespace vsr
