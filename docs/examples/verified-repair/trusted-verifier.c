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
            printf("FAIL: add(%d, %d): expected %d, got %d\n",
                   cases[i].a, cases[i].b,
                   cases[i].expected, actual);
            failures++;
        }
    }

    if (failures != 0) {
        return 1;
    }

    printf("PASS: %zu cases\n", count);
    return 0;
}
