#include <cassert>
#include <fstream>
#include <functional>
#include <iostream>

#include <nlohmann/json.hpp>

#include "job.h"

namespace {

using nlohmann::json;
namespace fs = std::filesystem;

fs::path root;

void write_file(const fs::path& path, const std::string& content = "x") {
    fs::create_directories(path.parent_path());
    std::ofstream stream(path, std::ios::binary);
    stream << content;
}

fs::path write_job(const json& raw, const std::string& name) {
    fs::path path = root / (name + ".json");
    std::ofstream stream(path, std::ios::binary);
    stream << raw.dump();
    return path;
}

void expect_error(const std::string& code, const std::function<void()>& fn) {
    bool matched = false;
    try {
        fn();
    } catch (const vsr::JobError& error) {
        matched = code == error.what();
        if (!matched) {
            std::cerr << "expected " << code << " got " << error.what() << '\n';
        }
    }
    assert(matched);
}

json valid_job() {
    return {
        {"schema", 1},
        {"input", (root / "input.mp4").string()},
        {"output", (root / "output.mp4").string()},
        {"inpaint_mode", "opencv"},
        {"ocr_model", "PP_OCRv5_MOBILE"},
        {"device", "cpu"},
        {"band_start", 0.58},
        {"models", {{"pp-ocrv5-mobile", {(root / "ocr" / "inference.onnx").string()}}}},
    };
}

} // namespace

int main() {
    root = fs::temp_directory_path() / "vsr-native-contract-test";
    fs::remove_all(root);
    fs::create_directories(root);
    write_file(root / "input.mp4");
    write_file(root / "ocr" / "inference.onnx");
    write_file(root / "auto" / "sttn-auto.ts");
    write_file(root / "det" / "sttn-det.ts");
    write_file(root / "lama" / "big-lama.pt");
    for (const char* name : {"ProPainter.ts", "raft-things.ts", "recurrent_flow_completion.ts"}) {
        write_file(root / "propainter" / name);
    }

    {
        vsr::Job job = vsr::load_job(write_job(valid_job(), "valid"));
        assert(job.inpaint_mode == "opencv" && job.ocr_model == "PP_OCRv5_MOBILE");
        assert(job.device == "cpu" && job.band_start == 0.58);
        assert(job.models.size() == 1 && job.models.at("pp-ocrv5-mobile").size() == 1);
    }
    for (const char* device : {"auto", "cuda", "cuda:0", "cuda:255"}) {
        json raw = valid_job();
        raw["device"] = device;
        assert(vsr::load_job(write_job(raw, "device")).device == device);
    }
    for (const char* device : {"dml", "vulkan", "", "DML", " dml", "cuda:01", "cuda:256", "cuda:", "cuda:-1", "cuda: 0", "cuda:0 "}) {
        json raw = valid_job();
        raw["device"] = device;
        expect_error("invalid_device", [&] { vsr::load_job(write_job(raw, "bad-device")); });
    }
    {
        json raw = valid_job();
        raw["band_start"] = 0.0;
        assert(vsr::load_job(write_job(raw, "band-zero")).band_start == 0.0);
        raw["band_start"] = 1.0;
        expect_error("invalid_band", [&] { vsr::load_job(write_job(raw, "band-one")); });
        raw["band_start"] = -0.1;
        expect_error("invalid_band", [&] { vsr::load_job(write_job(raw, "band-negative")); });
        raw["band_start"] = "0.5";
        expect_error("invalid_band", [&] { vsr::load_job(write_job(raw, "band-string")); });
    }
    {
        json raw = valid_job();
        raw["schema"] = 2;
        expect_error("invalid_job", [&] { vsr::load_job(write_job(raw, "schema")); });
        raw = valid_job();
        raw["extra"] = 1;
        expect_error("invalid_job", [&] { vsr::load_job(write_job(raw, "extra-key")); });
        raw = valid_job();
        raw.erase("device");
        expect_error("invalid_job", [&] { vsr::load_job(write_job(raw, "missing-key")); });
        raw = valid_job();
        raw["inpaint_mode"] = "STTN-AUTO";
        expect_error("invalid_job", [&] { vsr::load_job(write_job(raw, "mode-case")); });
        raw = valid_job();
        raw["ocr_model"] = "PP_OCRv4";
        expect_error("invalid_job", [&] { vsr::load_job(write_job(raw, "ocr-unknown")); });
    }
    {
        json raw = valid_job();
        raw["models"]["vsr-lama"] = {(root / "lama" / "big-lama.pt").string()};
        expect_error("model_binding_mismatch", [&] { vsr::load_job(write_job(raw, "unexpected-asset")); });
        raw = valid_job();
        raw["inpaint_mode"] = "sttn-auto";
        expect_error("model_binding_mismatch", [&] { vsr::load_job(write_job(raw, "auto-with-ocr")); });
        raw["models"] = {{"vsr-sttn-auto", {(root / "auto" / "sttn-auto.ts").string()}}};
        assert(vsr::load_job(write_job(raw, "auto-ok")).models.count("vsr-sttn-auto") == 1);
        raw = valid_job();
        raw["inpaint_mode"] = "lama";
        raw["models"] = {{"vsr-lama", {(root / "lama" / "big-lama.pt").string()}}};
        expect_error("model_binding_mismatch", [&] { vsr::load_job(write_job(raw, "lama-missing-ocr")); });
        raw["models"]["pp-ocrv5-mobile"] = {(root / "ocr" / "inference.onnx").string()};
        assert(vsr::load_job(write_job(raw, "lama-ok")).models.size() == 2);
        raw["ocr_model"] = "PP_OCRv5_SERVER";
        expect_error("model_binding_mismatch", [&] { vsr::load_job(write_job(raw, "lama-ocr-mismatch")); });
        write_file(root / "ocr-server" / "inference.onnx");
        raw["models"].erase("pp-ocrv5-mobile");
        raw["models"]["pp-ocrv5-server"] = {(root / "ocr-server" / "inference.onnx").string()};
        assert(vsr::load_job(write_job(raw, "lama-server-ok")).models.count("pp-ocrv5-server") == 1);
        raw = valid_job();
        raw["inpaint_mode"] = "sttn-det";
        raw["models"] = {{"vsr-sttn-det", {(root / "det" / "sttn-det.ts").string()}},
                         {"pp-ocrv5-mobile", {(root / "ocr" / "inference.onnx").string()}}};
        assert(vsr::load_job(write_job(raw, "det-ok")).models.size() == 2);
        raw["inpaint_mode"] = "propainter";
        raw["models"] = {{"vsr-propainter", {(root / "propainter" / "ProPainter.ts").string(),
                                             (root / "propainter" / "raft-things.ts").string(),
                                             (root / "propainter" / "recurrent_flow_completion.ts").string()}},
                         {"pp-ocrv5-mobile", {(root / "ocr" / "inference.onnx").string()}}};
        expect_error("model_binding_mismatch", [&] { vsr::load_job(write_job(raw, "propainter-missing-lama")); });
        raw["models"]["vsr-lama"] = {(root / "lama" / "big-lama.pt").string()};
        assert(vsr::load_job(write_job(raw, "propainter-ok")).models.size() == 3);
    }
    {
        json raw = valid_job();
        raw["input"] = "relative/input.mp4";
        expect_error("invalid_path", [&] { vsr::load_job(write_job(raw, "relative-input")); });
        raw = valid_job();
        raw["input"] = (root / "missing.mp4").string();
        expect_error("input_not_found", [&] { vsr::load_job(write_job(raw, "missing-input")); });
        raw = valid_job();
        raw["models"]["pp-ocrv5-mobile"] = json::array();
        expect_error("empty_model", [&] { vsr::load_job(write_job(raw, "empty-model")); });
        raw = valid_job();
        raw["models"]["pp-ocrv5-mobile"] = {(root / "ocr" / "missing.onnx").string()};
        expect_error("model_not_found", [&] { vsr::load_job(write_job(raw, "missing-model")); });
        raw = valid_job();
        raw["models"]["pp-ocrv5-mobile"] = {"relative/inference.onnx"};
        expect_error("model_not_found", [&] { vsr::load_job(write_job(raw, "relative-model")); });
    }
    assert(vsr::required_model_files("vsr-sttn-auto") == std::vector<std::string>{"sttn-auto.ts"});
    assert(vsr::required_model_files("vsr-lama") == std::vector<std::string>{"big-lama.pt"});
    assert(vsr::required_model_files("vsr-propainter").size() == 3);
    assert(vsr::required_model_files("pp-ocrv5-server") == std::vector<std::string>{"inference.onnx"});
    expect_error("invalid_models", [] { vsr::required_model_files("unknown"); });
    expect_error("invalid_job", [&] { vsr::load_job(root / "does-not-exist.json"); });

    fs::remove_all(root);
    std::cout << "vsr-native contract tests passed\n";
    return 0;
}
