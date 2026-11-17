export const BROKEN_SOURCE = `\
int add(int a, int b) {
    return a - b;
}
`;

export const WRONG_CANDIDATE = `\
int add(int a, int b) {
    return a * b;
}
`;

export const CORRECT_CANDIDATE = `\
int add(int a, int b) {
    return a + b;
}
`;

export const EXPECTED_TEST_OUTPUT = "PASS: 10 cases\n";

// Each expected sum fits in int; signed overflow is outside this task's contract.
export const TRUSTED_VERIFIER = `\
#include <limits.h>
#include <stdio.h>

int add(int a, int b);

int main(void) {
    struct {
        int a;
        int b;
        int expected;
    } cases[] = {
        {2, 3, 5},
        {-2, 3, 1},
        {0, 0, 0},
        {7, -4, 3},
        {-5, -6, -11},
        {INT_MAX, 0, INT_MAX},
        {INT_MIN, 0, INT_MIN},
        {INT_MAX, -1, INT_MAX - 1},
        {INT_MIN, 1, INT_MIN + 1},
        {1, INT_MAX - 1, INT_MAX},
    };

    size_t count = sizeof cases / sizeof cases[0];
    int failures = 0;

    for (size_t i = 0; i < count; ++i) {
        int actual = add(cases[i].a, cases[i].b);
        if (actual != cases[i].expected) {
            printf("FAIL: add(%d, %d): expected %d, got %d\\n",
                   cases[i].a, cases[i].b,
                   cases[i].expected, actual);
            failures++;
        }
    }

    if (failures != 0) {
        return 1;
    }

    printf("PASS: %zu cases\\n", count);
    return 0;
}
`;
