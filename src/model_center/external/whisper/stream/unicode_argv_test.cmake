if(NOT DEFINED EXE OR NOT DEFINED WORK)
  message(FATAL_ERROR "EXE and WORK are required")
endif()
file(REMOVE_RECURSE "${WORK}")
file(MAKE_DIRECTORY "${WORK}")
set(input "${WORK}/start.json")
file(WRITE "${input}" "{\"protocol\":\"fengshen.whispercpp.stream/v1\",\"type\":\"start\",\"request_id\":\"unicode-argv\",\"episode_number\":1,\"duration_sec\":1,\"format\":\"s16le/16000/1\",\"options\":{}}\n")
foreach(case IN ITEMS ascii chinese non_bmp)
  if(case STREQUAL "ascii")
    set(directory "${WORK}/ascii model")
  elseif(case STREQUAL "chinese")
    set(directory "${WORK}/模型 目录")
  else()
    set(directory "${WORK}/模型 😀")
  endif()
  file(MAKE_DIRECTORY "${directory}")
  execute_process(
    COMMAND "${EXE}" --fengshen-stream-v1 --model "${directory}/missing.bin" --threads 1
    INPUT_FILE "${input}"
    OUTPUT_VARIABLE output
    ERROR_VARIABLE error
    RESULT_VARIABLE result
    TIMEOUT 30
  )
  if(result EQUAL 0)
    message(FATAL_ERROR "${case}: missing model unexpectedly succeeded")
  endif()
  string(FIND "${output}" "\"error_code\":\"model_load\"" expected)
  if(expected EQUAL -1)
    message(FATAL_ERROR "${case}: expected model_load, got stdout=${output} stderr=${error} result=${result}")
  endif()
  string(FIND "${output}" "\"request_id\":\"unicode-argv\"" identity)
  string(FIND "${output}" "\"type\":\"ready\"" ready)
  string(FIND "${output}" "\"type\":\"final\"" final)
  if(identity EQUAL -1 OR NOT ready EQUAL -1 OR NOT final EQUAL -1)
    message(FATAL_ERROR "${case}: invalid response identity/lifecycle: ${output}")
  endif()
  message(STATUS "PASS stream Unicode argv ${case}")
endforeach()
