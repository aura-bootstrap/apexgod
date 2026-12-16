if(NOT DEFINED EXE OR NOT DEFINED WORK)
  message(FATAL_ERROR "EXE and WORK are required")
endif()
file(REMOVE_RECURSE "${WORK}")
file(MAKE_DIRECTORY "${WORK}")
foreach(directory IN ITEMS ascii chinese non_bmp)
  if(directory STREQUAL "ascii")
    set(path "${WORK}/media")
  elseif(directory STREQUAL "chinese")
    set(path "${WORK}/媒体 目录")
  else()
    set(path "${WORK}/媒体 😀")
  endif()
  file(MAKE_DIRECTORY "${path}/ocr")
  file(WRITE "${path}/input.mp4" "not-a-video")
  file(WRITE "${path}/ocr/inference.onnx" "x")
  set(job "${path}/job.json")
  # A valid opencv-mode job must reach media probing; any argv/path corruption
  # would instead surface as input_not_found/model_not_found/invalid_path.
  file(WRITE "${job}" "{\"schema\":1,\"input\":\"${path}/input.mp4\",\"output\":\"${path}/output.mp4\",\"inpaint_mode\":\"opencv\",\"ocr_model\":\"PP_OCRv5_MOBILE\",\"device\":\"cpu\",\"band_start\":0.58,\"models\":{\"pp-ocrv5-mobile\":[\"${path}/ocr/inference.onnx\"]}}")
  execute_process(
    COMMAND "${EXE}" --job "${job}"
    OUTPUT_VARIABLE output
    ERROR_VARIABLE error
    RESULT_VARIABLE result
    TIMEOUT 60
  )
  if(NOT result EQUAL 1)
    message(FATAL_ERROR "${directory}: expected exit 1, got ${result}; stdout=${output} stderr=${error}")
  endif()
  string(FIND "${error}" "invalid_media" found)
  if(found EQUAL -1)
    message(FATAL_ERROR "${directory}: expected invalid_media, got stdout=${output} stderr=${error}")
  endif()
  message(STATUS "PASS vsr-runner Unicode argv ${directory}")
endforeach()
